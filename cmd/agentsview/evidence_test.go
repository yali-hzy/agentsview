package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.kenn.io/agentsview/internal/evidence"
)

func runCaptureCLI(t *testing.T, args ...string) []byte {
	t.Helper()
	cmd := newRootCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	require.NoError(t, cmd.ExecuteContext(t.Context()), out.String())
	return out.Bytes()
}

func TestSelectedCaptureWorkflow(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(t.TempDir(), "中文")
	require.NoError(t, os.MkdirAll(root, 0700))
	native := []byte(`{"type":"session","id":"p","cwd":"coursework"}
{"type":"message","id":"1","message":{"role":"user","content":"Hello evidence"}}
`)
	require.NoError(t, os.WriteFile(filepath.Join(root, "example.log"), native, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[evidence.patterns]\npi=['*.log']\n"), 0600))
	flags := []string{"--root", "pi=" + root, "--data-dir", dir}
	var d evidence.Discovery
	require.NoError(t, json.Unmarshal(runCaptureCLI(t, append([]string{"discover"}, flags...)...), &d))
	require.Len(t, d.Sessions, 1)
	key := d.Sessions[0].Key
	id := strings.TrimSpace(string(runCaptureCLI(t, append([]string{"capture", key}, flags...)...)))
	assert.Equal(t, id, strings.TrimSpace(string(runCaptureCLI(t, append([]string{"capture", "session", key}, flags...)...))))
	assert.Contains(t, string(runCaptureCLI(t, "capture", "list", "--data-dir", dir, "--harness", "pi")), id)
	assert.Equal(t, native, runCaptureCLI(t, "capture", "show", id, "--artifact", "0", "--data-dir", dir))
	assert.Contains(t, string(runCaptureCLI(t, "capture", "show", id, "--record", "1", "--data-dir", dir)), "Hello evidence")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := newRootCommand()
	r, w := io.Pipe()
	defer r.Close()
	cmd.SetOut(w)
	cmd.SetArgs([]string{"capture", "serve", "--data-dir", dir})
	done := make(chan error, 1)
	go func() { e := cmd.ExecuteContext(ctx); _ = w.CloseWithError(e); done <- e }()
	line, e := bufio.NewReader(r).ReadString('\n')
	require.NoError(t, e)
	address := strings.TrimSuffix(strings.TrimSpace(line), "/captures")
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 20 * time.Second}
	defer client.CloseIdleConnections()
	for _, test := range []struct{ path, want string }{{"/captures", "已导出会话"}, {"/captures?id=" + id, "查看源记录"}, {"/captures?id=" + id + "&record=1", "Hello evidence"}, {"/api/v1/sessions", key}, {"/api/v1/sessions/" + key + "/messages", "Hello evidence"}, {"/", "<html"}} {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, address+test.path, nil)
		require.NoError(t, e)
		res, e := client.Do(req)
		require.NoError(t, e)
		body, e := io.ReadAll(res.Body)
		res.Body.Close()
		require.NoError(t, e)
		assert.Equal(t, 200, res.StatusCode, test.path)
		assert.Contains(t, strings.ToLower(string(body)), strings.ToLower(test.want), test.path)
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, address+"/captures", nil)
	require.NoError(t, e)
	res, e := client.Do(req)
	require.NoError(t, e)
	res.Body.Close()
	assert.Equal(t, 405, res.StatusCode)
	cancel()
	require.NoError(t, <-done)
}
