package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grunclepug/tabula/internal/database"
	"github.com/grunclepug/tabula/web"
)

type testEnv struct {
	srv      *Server
	db       *database.DB
	docsRoot string
	dataDir  string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	tmp := t.TempDir()
	docsRoot := filepath.Join(tmp, "docs")
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(docsRoot, 0o755); err != nil {
		t.Fatalf("MkdirAll docsRoot: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll dataDir: %v", err)
	}

	return newTestEnvWithPaths(t, docsRoot, dataDir)
}

func newTestEnvWithPaths(t *testing.T, docsRoot, dataDir string) *testEnv {
	t.Helper()
	db, err := database.New(context.Background(), filepath.Join(dataDir, "tabula.db"))
	if err != nil {
		t.Fatalf("database.New: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("db.Close: %v", err)
		}
	})

	srv := New(db, docsRoot, dataDir, "0.2.0-test")
	return &testEnv{
		srv:      srv,
		db:       db,
		docsRoot: docsRoot,
		dataDir:  dataDir,
	}
}

func (e *testEnv) do(req *http.Request) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	e.srv.Handler().ServeHTTP(rr, req)
	return rr
}

func samplePNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.SetRGBA(0, 0, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func multipartUploadRequest(t *testing.T, filename string, data []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("icon", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("Write file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/upload/icon", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func TestStaticAssetsAndNoCDN(t *testing.T) {
	env := newTestEnv(t)

	for _, path := range []string{"/", "/manage"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rr := env.do(req)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rr.Code)
		}

		body := rr.Body.String()
		for _, forbidden := range []string{"unpkg.com", "cdn.jsdelivr.net", "htmx.org@", "<script>", "onclick=", "onchange=", "hx-on"} {
			if strings.Contains(body, forbidden) {
				t.Errorf("GET %s contains forbidden substring %q", path, forbidden)
			}
		}
		for _, required := range []string{
			`/static/js/htmx.min.js`,
			`/static/js/app.js`,
			`/static/css/style.css`,
			`<meta name="htmx-config" content='{"noSwap":[204,304,"4xx","5xx"]}'>`,
		} {
			if !strings.Contains(body, required) {
				t.Errorf("GET %s missing required substring %q", path, required)
			}
		}

		csp := rr.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self'") {
			t.Errorf("GET %s CSP = %q, want script-src 'self'", path, csp)
		}
		if got := rr.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("GET %s X-Content-Type-Options = %q, want nosniff", path, got)
		}
	}

	// Verify vendored htmx 4.0.2 is served locally.
	htmxReq := httptest.NewRequest(http.MethodGet, "/static/js/htmx.min.js", nil)
	htmxRR := env.do(htmxReq)
	if htmxRR.Code != http.StatusOK {
		t.Fatalf("GET /static/js/htmx.min.js status = %d, want 200", htmxRR.Code)
	}
	if !strings.Contains(htmxRR.Body.String(), web.HTMXVersion) {
		t.Errorf("vendored htmx.min.js does not contain version %q", web.HTMXVersion)
	}

	// Verify static app.js uses htmx 4 renamed events.
	appReq := httptest.NewRequest(http.MethodGet, "/static/js/app.js", nil)
	appRR := env.do(appReq)
	if appRR.Code != http.StatusOK {
		t.Fatalf("GET /static/js/app.js status = %d, want 200", appRR.Code)
	}
	appJS := appRR.Body.String()
	for _, evt := range []string{"htmx:before:request", "htmx:after:swap", "htmx:after:request", "htmx:response:error", "htmx:error"} {
		if !strings.Contains(appJS, evt) {
			t.Errorf("app.js missing htmx 4 event %q", evt)
		}
	}

	// Unknown route returns 404.
	notFoundRR := env.do(httptest.NewRequest(http.MethodGet, "/does-not-exist", nil))
	if notFoundRR.Code != http.StatusNotFound {
		t.Errorf("GET /does-not-exist status = %d, want 404", notFoundRR.Code)
	}
}

func TestHTMX4MorphFlowsAndCRUD(t *testing.T) {
	env := newTestEnv(t)

	// Create group.
	form := url.Values{"name": {"Core Services"}}
	req := httptest.NewRequest(http.MethodPost, "/groups", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := env.do(req)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /groups status = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	groupHTML := rr.Body.String()
	for _, want := range []string{
		`id="group-1"`,
		`id="group-content-1"`,
		`hx-target:inherited="#group-name-1"`,
		`hx-swap:inherited="innerMorph"`,
		`hx-target="#group-content-1" hx-swap="outerMorph"`,
		`hx-swap="delete"`,
		`hx-swap="innerMorph"`,
		`min-h-24`,
	} {
		if !strings.Contains(groupHTML, want) {
			t.Errorf("POST /groups HTML missing %q", want)
		}
	}

	// Toggle collapse returns inner group-content-1 without overwriting outer #group-1 position/size styles.
	rr = env.do(httptest.NewRequest(http.MethodPut, "/groups/1/collapse?manage=true", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT /groups/1/collapse status = %d, want 200", rr.Code)
	}
	collapseHTML := rr.Body.String()
	if !strings.Contains(collapseHTML, `id="group-content-1"`) {
		t.Error("expected collapsed response to contain group-content-1")
	}
	if strings.Contains(collapseHTML, `id="group-1"`) {
		t.Error("collapse response must not replace outer group-1 container (preserves unsaved layout)")
	}
	if strings.Contains(collapseHTML, `id="group-body-1"`) {
		t.Error("expected collapsed group to omit group-body-1")
	}

	// Collapse missing group returns 404.
	rr = env.do(httptest.NewRequest(http.MethodPut, "/groups/999/collapse?manage=true", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("PUT /groups/999/collapse status = %d, want 404", rr.Code)
	}

	// Rename group flow.
	rr = env.do(httptest.NewRequest(http.MethodGet, "/groups/1/edit-name", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `id="group-name-form-1"`) {
		t.Fatalf("GET /groups/1/edit-name failed: status=%d body=%s", rr.Code, rr.Body.String())
	}

	emptyRename := httptest.NewRequest(http.MethodPut, "/groups/1/name", strings.NewReader(url.Values{"name": {"   "}}.Encode()))
	emptyRename.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if got := env.do(emptyRename).Code; got != http.StatusBadRequest {
		t.Fatalf("empty rename status = %d, want 400", got)
	}

	renameReq := httptest.NewRequest(http.MethodPut, "/groups/1/name", strings.NewReader(url.Values{"name": {"Platform"}}.Encode()))
	renameReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr = env.do(renameReq)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Platform") {
		t.Fatalf("PUT /groups/1/name failed: status=%d body=%s", rr.Code, rr.Body.String())
	}

	// New node form uses htmx 4 autocomplete trigger + hx-sync + innerMorph and has zero inline scripts.
	rr = env.do(httptest.NewRequest(http.MethodGet, "/nodes/new?group_id=1", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /nodes/new status = %d, want 200", rr.Code)
	}
	formHTML := rr.Body.String()
	if strings.Contains(formHTML, "<script") || strings.Contains(formHTML, "onclick=") {
		t.Error("node_form should not contain inline script or onclick handlers")
	}
	for _, want := range []string{
		`hx-trigger="input changed delay:200ms"`,
		`hx-sync="this:replace"`,
		`hx-swap="innerMorph"`,
	} {
		if !strings.Contains(formHTML, want) {
			t.Errorf("node_form missing %q: %s", want, formHTML)
		}
	}

	// Create node.
	nodeVals := url.Values{
		"group_id":     {"1"},
		"name":         {"Gitea"},
		"service_url":  {"https://git.example.com"},
		"description":  {"Git host"},
		"docs_path":    {"notes/git & ci.md"},
		"health_check": {"true"},
	}
	createNodeReq := httptest.NewRequest(http.MethodPost, "/nodes", strings.NewReader(nodeVals.Encode()))
	createNodeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr = env.do(createNodeReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /nodes status = %d, want 200 (%s)", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("HX-Trigger"); got != "closeModal" {
		t.Errorf("POST /nodes HX-Trigger = %q, want closeModal", got)
	}
	nodeHTML := rr.Body.String()
	for _, want := range []string{
		`id="node-1"`,
		`hx-get="/docs/view?path=notes%2Fgit&#43;%26&#43;ci.md"`,
		`hx-swap="innerMorph"`,
		`hx-swap="delete"`,
	} {
		if !strings.Contains(nodeHTML, want) {
			t.Errorf("POST /nodes HTML missing %q\n%s", want, nodeHTML)
		}
	}

	// Get node and group name fragments directly.
	if rr := env.do(httptest.NewRequest(http.MethodGet, "/nodes/1", nil)); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `id="node-1"`) {
		t.Fatalf("GET /nodes/1 failed: status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := env.do(httptest.NewRequest(http.MethodGet, "/groups/1/name", nil)); rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Platform") {
		t.Fatalf("GET /groups/1/name failed: status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := env.do(httptest.NewRequest(http.MethodGet, "/nodes/1abc", nil)); rr.Code != http.StatusBadRequest {
		t.Fatalf("GET /nodes/1abc status = %d, want 400", rr.Code)
	}

	// Edit node form targets #node-1 with outerMorph.
	rr = env.do(httptest.NewRequest(http.MethodGet, "/nodes/1/edit", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /nodes/1/edit status = %d, want 200", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), `hx-put="/nodes/1" hx-target="#node-1" hx-swap="outerMorph"`) {
		t.Errorf("edit node form missing outerMorph swap on #node-1: %s", rr.Body.String())
	}

	// Update node.
	nodeVals.Set("name", "Forgejo")
	updateNodeReq := httptest.NewRequest(http.MethodPut, "/nodes/1", strings.NewReader(nodeVals.Encode()))
	updateNodeReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr = env.do(updateNodeReq)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Forgejo") {
		t.Fatalf("PUT /nodes/1 failed: status=%d body=%s", rr.Code, rr.Body.String())
	}
	if got := rr.Header().Get("HX-Trigger"); got != "closeModal" {
		t.Errorf("PUT /nodes/1 HX-Trigger = %q, want closeModal", got)
	}

	// Save layout and reorder nodes.
	layoutBody, _ := json.Marshal([]database.LayoutUpdate{{ID: 1, PosX: 60, PosY: 120, Width: 360, Height: 240}})
	layoutReq := httptest.NewRequest(http.MethodPost, "/layout/save", bytes.NewReader(layoutBody))
	if got := env.do(layoutReq).Code; got != http.StatusOK {
		t.Fatalf("POST /layout/save status = %d, want 200", got)
	}

	reorderBody, _ := json.Marshal([]database.NodeReorderUpdate{{ID: 1, GroupID: 1}})
	reorderReq := httptest.NewRequest(http.MethodPut, "/nodes/reorder", bytes.NewReader(reorderBody))
	if got := env.do(reorderReq).Code; got != http.StatusOK {
		t.Fatalf("PUT /nodes/reorder status = %d, want 200", got)
	}

	// Delete node and group.
	if got := env.do(httptest.NewRequest(http.MethodDelete, "/nodes/1", nil)).Code; got != http.StatusOK {
		t.Fatalf("DELETE /nodes/1 status = %d, want 200", got)
	}
	if got := env.do(httptest.NewRequest(http.MethodDelete, "/groups/1", nil)).Code; got != http.StatusOK {
		t.Fatalf("DELETE /groups/1 status = %d, want 200", got)
	}
}

func TestDocsAutocompleteAndView(t *testing.T) {
	tmp := t.TempDir()
	realDocsRoot := filepath.Join(tmp, "real-docs")
	symlinkDocsRoot := filepath.Join(tmp, "linked-docs")
	dataDir := filepath.Join(tmp, "data")
	if err := os.MkdirAll(filepath.Join(realDocsRoot, "notes"), 0o755); err != nil {
		t.Fatalf("MkdirAll notes: %v", err)
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatalf("MkdirAll dataDir: %v", err)
	}
	if err := os.Symlink(realDocsRoot, symlinkDocsRoot); err != nil {
		t.Fatalf("Symlink docsRoot: %v", err)
	}

	if err := os.WriteFile(filepath.Join(realDocsRoot, "notes", "a & b.md"), []byte("# Hello Vault\n\nParagraph."), 0o644); err != nil {
		t.Fatalf("WriteFile a & b.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(realDocsRoot, "..leading.md"), []byte("# Leading Dots"), 0o644); err != nil {
		t.Fatalf("WriteFile ..leading.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(realDocsRoot, "secret.txt"), []byte("not markdown"), 0o644); err != nil {
		t.Fatalf("WriteFile secret.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(realDocsRoot, "huge.md"), bytes.Repeat([]byte("a"), (5<<20)+10), 0o644); err != nil {
		t.Fatalf("WriteFile huge.md: %v", err)
	}

	outsideFile := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outsideFile, []byte("# Secret"), 0o644); err != nil {
		t.Fatalf("WriteFile outsideFile: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(realDocsRoot, "escape.md")); err != nil {
		t.Fatalf("Symlink escape.md: %v", err)
	}

	// Pass the symlinked docs root to ensure resolution works for both autocomplete and view.
	env := newTestEnvWithPaths(t, symlinkDocsRoot, dataDir)

	// Autocomplete accepts htmx input parameter name (docs_path) and legacy q.
	for _, query := range []string{"docs_path=notes", "q=notes"} {
		rr := env.do(httptest.NewRequest(http.MethodGet, "/docs/autocomplete?"+query, nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /docs/autocomplete?%s status = %d, want 200", query, rr.Code)
		}
		body := rr.Body.String()
		if !strings.Contains(body, `data-doc-path="notes/a &amp; b.md"`) {
			t.Errorf("autocomplete?%s missing escaped doc path: %s", query, body)
		}
		if strings.Contains(body, "onclick=") {
			t.Errorf("autocomplete?%s contains inline onclick", query)
		}
	}

	// Empty query clears results with 200 OK.
	rr := env.do(httptest.NewRequest(http.MethodGet, "/docs/autocomplete?docs_path=", nil))
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != "" {
		t.Fatalf("empty autocomplete = (%d, %q), want (200, empty)", rr.Code, rr.Body.String())
	}

	// View valid doc with special characters.
	viewURL := "/docs/view?path=" + url.QueryEscape("notes/a & b.md")
	rr = env.do(httptest.NewRequest(http.MethodGet, viewURL, nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200 (%s)", viewURL, rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "<h1>Hello Vault</h1>") || !strings.Contains(rr.Body.String(), `id="docs-modal"`) {
		t.Errorf("unexpected docs modal body: %s", rr.Body.String())
	}

	// File starting with ".." inside docsRoot is allowed.
	rr = env.do(httptest.NewRequest(http.MethodGet, "/docs/view?path=..leading.md", nil))
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "<h1>Leading Dots</h1>") {
		t.Fatalf("GET ..leading.md failed: status=%d body=%s", rr.Code, rr.Body.String())
	}

	// Traversal, absolute path, escaping symlink, and non-markdown files are all blocked with 403.
	for _, bad := range []string{"../secret.md", "/etc/passwd", "escape.md", "secret.txt"} {
		rr = env.do(httptest.NewRequest(http.MethodGet, "/docs/view?path="+url.QueryEscape(bad), nil))
		if rr.Code != http.StatusForbidden {
			t.Errorf("GET /docs/view?path=%s status = %d, want 403", bad, rr.Code)
		}
	}

	// Oversized markdown file returns 413.
	rr = env.do(httptest.NewRequest(http.MethodGet, "/docs/view?path=huge.md", nil))
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("GET huge.md status = %d, want 413", rr.Code)
	}

	// Missing doc returns 404.
	rr = env.do(httptest.NewRequest(http.MethodGet, "/docs/view?path=missing.md", nil))
	if rr.Code != http.StatusNotFound {
		t.Errorf("GET missing doc status = %d, want 404", rr.Code)
	}
}

func TestUploadIconValidationLimitsAndCleanup(t *testing.T) {
	env := newTestEnv(t)

	// Non-image payload is rejected with 415.
	badRR := env.do(multipartUploadRequest(t, "fake.png", []byte("not-a-real-image")))
	if badRR.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("non-image upload status = %d, want 415 (%s)", badRR.Code, badRR.Body.String())
	}

	// Oversized upload (> 10 MiB) is rejected with 413.
	oversized := bytes.Repeat([]byte("A"), (11<<20)+1024)
	bigRR := env.do(multipartUploadRequest(t, "huge.png", oversized))
	if bigRR.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload status = %d, want 413 (%s)", bigRR.Code, bigRR.Body.String())
	}

	uploadPNG := func(filename string, c color.RGBA) string {
		t.Helper()
		rr := env.do(multipartUploadRequest(t, filename, samplePNG(t, c)))
		if rr.Code != http.StatusOK {
			t.Fatalf("POST /upload/icon status = %d, want 200 (%s)", rr.Code, rr.Body.String())
		}
		return strings.TrimSpace(rr.Body.String())
	}

	usedPath := uploadPNG("logo.png", color.RGBA{R: 255, A: 255})
	freshPendingPath := uploadPNG("pending.png", color.RGBA{G: 255, A: 255})
	agedOrphanPath := uploadPNG("orphan.png", color.RGBA{B: 255, A: 255})

	// Backdate only agedOrphanPath past the 15-minute grace period.
	agedAbsPath := filepath.Join(env.dataDir, strings.TrimPrefix(agedOrphanPath, "/"))
	oldTime := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(agedAbsPath, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes aged orphan: %v", err)
	}

	// Serve uploaded file.
	if got := env.do(httptest.NewRequest(http.MethodGet, usedPath, nil)).Code; got != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", usedPath, got)
	}

	// Attach usedPath to a node, then trigger cleanup via deleting a second node.
	g, err := env.db.CreateGroup(context.Background(), "Apps")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := env.db.CreateNode(context.Background(), database.Node{
		GroupID:    g.ID,
		Name:       "App1",
		ServiceURL: "https://app1.example.com",
		IconSource: usedPath,
		IconType:   "upload",
	}); err != nil {
		t.Fatalf("CreateNode: %v", err)
	}
	tempNode, err := env.db.CreateNode(context.Background(), database.Node{
		GroupID:    g.ID,
		Name:       "Temp",
		ServiceURL: "https://temp.example.com",
		IconType:   "url",
	})
	if err != nil {
		t.Fatalf("CreateNode temp: %v", err)
	}

	delReq := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/nodes/%d", tempNode.ID), nil)
	if got := env.do(delReq).Code; got != http.StatusOK {
		t.Fatalf("DELETE temp node status = %d, want 200", got)
	}

	// Referenced icon and fresh in-flight upload remain; aged orphan icon was removed.
	if _, err := os.Stat(filepath.Join(env.dataDir, strings.TrimPrefix(usedPath, "/"))); err != nil {
		t.Errorf("expected used icon %s to exist: %v", usedPath, err)
	}
	if _, err := os.Stat(filepath.Join(env.dataDir, strings.TrimPrefix(freshPendingPath, "/"))); err != nil {
		t.Errorf("expected fresh pending icon %s to survive grace period: %v", freshPendingPath, err)
	}
	if _, err := os.Stat(agedAbsPath); !os.IsNotExist(err) {
		t.Errorf("expected aged orphan icon %s to be deleted, stat err = %v", agedOrphanPath, err)
	}
}

func TestGracefulShutdown(t *testing.T) {
	env := newTestEnv(t)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- env.srv.Start(ctx, "localhost:0")
	}()

	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Start returned error on shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("server did not shut down within 3s")
	}
}
