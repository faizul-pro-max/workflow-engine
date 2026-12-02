//go:build e2e

// Package e2e drives the real server binary over HTTP for every driver listed in E2E_DRIVERS
// (memory | postgres | mongo; default memory) and checks the webhook deliveries of the outbox
// relay with an in-process, signature-verifying receiver.
//
//	E2E_DRIVERS=memory                     go test -tags e2e -count=1 -v ./test/e2e/...
//	E2E_DRIVERS=postgres E2E_POSTGRES_DSN=postgres://...  (each run uses its own schema e2e_<rand>)
//	E2E_DRIVERS=mongo    E2E_MONGO_URI=mongodb://...?directConnection=true (database wf_e2e_<rand>)
//
// A driver whose DSN variable is missing is skipped, unless REQUIRE_INTEGRATION=1 (then it fails).
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const (
	webhookSecret = "e2e-webhook-secret"
	apiToken      = "e2e-api-token"
	readyTimeout  = 60 * time.Second
)

var (
	repoRoot    string
	serverBin   string
	receiverBin string
)

func TestMain(m *testing.M) { os.Exit(runMain(m)) }

func runMain(m *testing.M) int {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: resolve repo root:", err)
		return 1
	}
	repoRoot = root
	dir, err := os.MkdirTemp("", "wf-e2e-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "e2e: temp dir:", err)
		return 1
	}
	defer os.RemoveAll(dir)

	serverBin = filepath.Join(dir, "server")
	receiverBin = filepath.Join(dir, "webhook-receiver")
	for pkg, out := range map[string]string{"./cmd/server": serverBin, "./cmd/webhook-receiver": receiverBin} {
		if err := goBuild(pkg, out); err != nil {
			fmt.Fprintln(os.Stderr, "e2e:", err)
			return 1
		}
	}
	return m.Run()
}

// goBuild compiles pkg; when the tests run with -race the binaries are race-enabled too, so
// data races inside the server under concurrent load are detected (see serverProc.stop).
func goBuild(pkg, out string) error {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return fmt.Errorf("go toolchain not found in PATH: %w", err)
	}
	args := []string{"build"}
	if raceEnabled {
		args = append(args, "-race")
	}
	args = append(args, "-o", out, pkg)
	cmd := exec.Command(goBin, args...)
	cmd.Dir = repoRoot
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build %s: %w\n%s", pkg, err, buf.String())
	}
	return nil
}

// drivers returns the drivers requested through E2E_DRIVERS (default "memory").
func drivers() []string {
	raw := os.Getenv("E2E_DRIVERS")
	if strings.TrimSpace(raw) == "" {
		raw = "memory"
	}
	var out []string
	for _, d := range strings.Split(raw, ",") {
		if d = strings.TrimSpace(strings.ToLower(d)); d != "" {
			out = append(out, d)
		}
	}
	return out
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// requireEnv returns the variable or skips (fails with REQUIRE_INTEGRATION=1).
func requireEnv(t *testing.T, key string) string {
	t.Helper()
	v := os.Getenv(key)
	if v == "" {
		if os.Getenv("REQUIRE_INTEGRATION") == "1" {
			t.Fatalf("%s is not set but REQUIRE_INTEGRATION=1", key)
		}
		t.Skipf("%s not set; skipping this driver", key)
	}
	return v
}

// driverEnv returns the server environment for one driver with per-run isolation
// (a fresh Postgres schema or Mongo database) and registers its removal.
func driverEnv(t *testing.T, driver string) map[string]string {
	t.Helper()
	switch driver {
	case "memory":
		return map[string]string{"DB_DRIVER": "memory"}
	case "postgres":
		dsn := requireEnv(t, "E2E_POSTGRES_DSN")
		schema := "e2e_" + randHex(6)
		t.Cleanup(func() { dropPostgresSchema(t, dsn, schema) })
		return map[string]string{"DB_DRIVER": "postgres", "POSTGRES_DSN": dsn, "POSTGRES_SCHEMA": schema}
	case "mongo":
		uri := requireEnv(t, "E2E_MONGO_URI")
		db := "wf_e2e_" + randHex(6)
		t.Cleanup(func() { dropMongoDatabase(t, uri, db) })
		return map[string]string{"DB_DRIVER": "mongo", "MONGO_URI": uri, "MONGO_DATABASE": db}
	default:
		t.Fatalf("unknown driver %q in E2E_DRIVERS (memory | postgres | mongo)", driver)
		return nil
	}
}

func dropPostgresSchema(t *testing.T, dsn, schema string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Errorf("cleanup: connect postgres: %v", err)
		return
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
		t.Errorf("cleanup: drop schema %s: %v", schema, err)
	}
}

func dropMongoDatabase(t *testing.T, uri, db string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Errorf("cleanup: connect mongo: %v", err)
		return
	}
	defer func() { _ = client.Disconnect(ctx) }()
	if err := client.Database(db).Drop(ctx); err != nil {
		t.Errorf("cleanup: drop database %s: %v", db, err)
	}
}

// freeAddr reserves an ephemeral loopback port. The tiny window between Close and the child's
// bind is covered by startProcess retrying on an early exit.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// process is a child binary (server or receiver) with its combined output captured to a file.
type process struct {
	name    string
	base    string
	cmd     *exec.Cmd
	logPath string
	done    chan struct{}
	waitErr error
}

// startProcess launches bin with a minimal environment plus env, waits until GET readyPath
// returns 200 and registers a graceful stop. addrVar names the variable that receives the
// listen address (HTTP_ADDR for the server, ADDR for the receiver).
func startProcess(t *testing.T, name, bin, addrVar, readyPath string, env map[string]string) *process {
	t.Helper()
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		p, err := tryStart(t, name, bin, addrVar, readyPath, env)
		if err == nil {
			t.Cleanup(func() { p.stop(t) })
			return p
		}
		lastErr = err
		t.Logf("%s start attempt %d failed: %v", name, attempt, err)
	}
	t.Fatalf("could not start %s: %v", name, lastErr)
	return nil
}

func tryStart(t *testing.T, name, bin, addrVar, readyPath string, env map[string]string) (*process, error) {
	addr := freeAddr(t)
	logFile, err := os.CreateTemp(t.TempDir(), name+"-*.log")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(bin)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), addrVar + "=" + addr}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, err
	}
	p := &process{name: name, base: "http://" + addr, cmd: cmd, logPath: logFile.Name(), done: make(chan struct{})}
	go func() {
		p.waitErr = cmd.Wait()
		_ = logFile.Close()
		close(p.done)
	}()

	hc := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(readyTimeout)
	for time.Now().Before(deadline) {
		select {
		case <-p.done:
			return nil, fmt.Errorf("%s exited before becoming ready (%v):\n%s", name, p.waitErr, p.tail(40))
		default:
		}
		resp, err := hc.Get(p.base + readyPath)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return p, nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	<-p.done
	return nil, fmt.Errorf("%s not ready within %s:\n%s", name, readyTimeout, p.tail(40))
}

// stop sends SIGINT, waits for a graceful exit and fails the test if the child crashed,
// reported a data race or panicked.
func (p *process) stop(t *testing.T) {
	select {
	case <-p.done:
		t.Errorf("%s exited unexpectedly during the test (%v):\n%s", p.name, p.waitErr, p.tail(60))
		return
	default:
	}
	_ = p.cmd.Process.Signal(syscall.SIGINT)
	select {
	case <-p.done:
	case <-time.After(20 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
		t.Errorf("%s did not stop within 20s after SIGINT", p.name)
	}
	logs, _ := os.ReadFile(p.logPath)
	if bytes.Contains(logs, []byte("WARNING: DATA RACE")) {
		t.Errorf("%s reported a data race:\n%s", p.name, logs)
	}
	if bytes.Contains(logs, []byte("panic serving request")) || bytes.Contains(logs, []byte("goroutine ")) && bytes.Contains(logs, []byte("panic:")) {
		t.Errorf("%s panicked:\n%s", p.name, p.tail(80))
	}
	var exitErr *exec.ExitError
	if p.waitErr != nil && !errors.As(p.waitErr, &exitErr) {
		t.Errorf("%s wait: %v", p.name, p.waitErr)
	} else if p.waitErr != nil {
		t.Errorf("%s exited with %v:\n%s", p.name, p.waitErr, p.tail(40))
	}
	t.Logf("%s log: %d lines, %d at level ERROR", p.name, bytes.Count(logs, []byte("\n")), bytes.Count(logs, []byte(`"level":"ERROR"`)))
}

// tail returns the last n lines of the child's output.
func (p *process) tail(n int) string {
	f, err := os.Open(p.logPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > n {
			lines = lines[1:]
		}
	}
	return strings.Join(lines, "\n")
}

// serverEnv is the environment of the server under test (PLAN WP8), merged with driver vars.
func serverEnv(driver map[string]string, webhookURL string) map[string]string {
	env := map[string]string{
		"WEBHOOK_URL":          webhookURL,
		"WEBHOOK_SECRET":       webhookSecret,
		"WEBHOOK_TIMEOUT":      "5s",
		"OUTBOX_POLL_INTERVAL": "100ms",
		"OUTBOX_BACKOFF_BASE":  "200ms",
		"OUTBOX_BACKOFF_MAX":   "2s",
		"OUTBOX_LEASE":         "30s",
		"ENGINE_MAX_RETRIES":   "20",
		"API_TOKEN":            apiToken,
		"LOG_LEVEL":            "info",
	}
	for k, v := range driver {
		env[k] = v
	}
	return env
}
