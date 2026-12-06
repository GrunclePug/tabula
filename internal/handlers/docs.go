package handlers

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yuin/goldmark"
)

const (
	maxDocBytes             = 5 << 20  // 5 MiB max markdown document size
	maxIconFileBytes        = 10 << 20 // 10 MiB max uploaded icon file size
	maxIconRequestBytes     = maxIconFileBytes + (1 << 20)
	defaultIconCleanupGrace = 15 * time.Minute
)

func resolveDocsRoot(docsRoot string) string {
	absPath, err := filepath.Abs(docsRoot)
	if err != nil {
		return docsRoot
	}
	if resolved, err := filepath.EvalSymlinks(absPath); err == nil {
		return resolved
	}
	return absPath
}

func (h *Handler) DocsAutocomplete(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("docs_path"))
	if query == "" {
		query = strings.TrimSpace(r.URL.Query().Get("q"))
	}
	if query == "" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		return
	}

	lowerQuery := strings.ToLower(query)
	var results []string
	err := filepath.WalkDir(h.docsRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			relPath, err := filepath.Rel(h.docsRoot, path)
			if err != nil {
				return nil
			}
			relPath = filepath.ToSlash(relPath)
			if strings.Contains(strings.ToLower(relPath), lowerQuery) {
				results = append(results, relPath)
			}
		}
		if len(results) >= 10 {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		slog.Error("autocomplete walking error", "err", err)
		http.Error(w, "Failed to scan documents", http.StatusInternalServerError)
		return
	}

	h.render(w, "autocomplete_results", results)
}

func (h *Handler) DocsView(w http.ResponseWriter, r *http.Request) {
	docPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if docPath == "" {
		http.Error(w, "Missing path parameter", http.StatusBadRequest)
		return
	}
	if filepath.IsAbs(docPath) {
		slog.Warn("attempted absolute path access", "path", docPath)
		http.Error(w, "Forbidden path access", http.StatusForbidden)
		return
	}

	cleanPath := filepath.Clean(docPath)
	if cleanPath == "." || cleanPath == ".." || strings.HasPrefix(cleanPath, ".."+string(filepath.Separator)) {
		slog.Warn("attempted directory traversal", "path", docPath)
		http.Error(w, "Forbidden path access", http.StatusForbidden)
		return
	}
	if !strings.EqualFold(filepath.Ext(cleanPath), ".md") {
		slog.Warn("rejected non-markdown document request", "path", docPath)
		http.Error(w, "Forbidden path access", http.StatusForbidden)
		return
	}

	root, err := os.OpenRoot(h.docsRoot)
	if err != nil {
		slog.Error("failed to open docs root", "err", err)
		http.Error(w, "Failed to open document root", http.StatusInternalServerError)
		return
	}
	defer root.Close()

	f, err := root.Open(filepath.ToSlash(cleanPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "Document not found or unreadable", http.StatusNotFound)
			return
		}
		slog.Warn("rejected document access", "path", docPath, "err", err)
		http.Error(w, "Forbidden path access", http.StatusForbidden)
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "Forbidden path access", http.StatusForbidden)
		return
	}

	content, err := io.ReadAll(io.LimitReader(f, maxDocBytes+1))
	if err != nil {
		slog.Error("failed to read document", "path", cleanPath, "err", err)
		http.Error(w, "Document not found or unreadable", http.StatusInternalServerError)
		return
	}
	if len(content) > maxDocBytes {
		http.Error(w, "Document exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
		return
	}

	var buf bytes.Buffer
	if err := goldmark.Convert(content, &buf); err != nil {
		slog.Error("failed to convert markdown to HTML", "path", cleanPath, "err", err)
		http.Error(w, "Failed to parse document content", http.StatusInternalServerError)
		return
	}

	data := struct {
		Title   string
		Content template.HTML
	}{
		Title:   filepath.Base(cleanPath),
		Content: template.HTML(buf.String()),
	}

	h.render(w, "modal", data)
}

func detectImageExt(data []byte) (string, bool) {
	switch http.DetectContentType(data) {
	case "image/png":
		return ".png", true
	case "image/jpeg":
		return ".jpg", true
	case "image/gif":
		return ".gif", true
	case "image/webp":
		return ".webp", true
	case "image/vnd.microsoft.icon", "image/x-icon":
		return ".ico", true
	case "image/bmp":
		return ".bmp", true
	default:
		return "", false
	}
}

func (h *Handler) UploadIcon(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxIconRequestBytes)

	if err := r.ParseMultipartForm(maxIconFileBytes); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			http.Error(w, "Uploaded icon exceeds maximum size (10 MiB)", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Invalid multipart upload", http.StatusBadRequest)
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	file, _, err := r.FormFile("icon")
	if err != nil {
		http.Error(w, "Missing icon file", http.StatusBadRequest)
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxIconFileBytes+1))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			http.Error(w, "Uploaded icon exceeds maximum size (10 MiB)", http.StatusRequestEntityTooLarge)
			return
		}
		slog.Error("failed to read uploaded icon", "err", err)
		http.Error(w, "Failed to read uploaded icon", http.StatusBadRequest)
		return
	}
	if len(data) == 0 {
		http.Error(w, "Empty icon file", http.StatusBadRequest)
		return
	}
	if len(data) > maxIconFileBytes {
		http.Error(w, "Uploaded icon exceeds maximum size (10 MiB)", http.StatusRequestEntityTooLarge)
		return
	}

	ext, ok := detectImageExt(data)
	if !ok {
		http.Error(w, "Unsupported image format", http.StatusUnsupportedMediaType)
		return
	}

	uploadsDir := filepath.Join(h.dataDir, "uploads")
	if err := os.MkdirAll(uploadsDir, 0o755); err != nil {
		slog.Error("failed to create uploads directory", "dir", uploadsDir, "err", err)
		http.Error(w, "Failed to prepare upload directory", http.StatusInternalServerError)
		return
	}

	randomBytes := make([]byte, 8)
	if _, err := rand.Read(randomBytes); err != nil {
		slog.Error("failed to generate upload filename", "err", err)
		http.Error(w, "Failed to generate filename", http.StatusInternalServerError)
		return
	}
	filename := hex.EncodeToString(randomBytes) + ext

	dstPath := filepath.Join(uploadsDir, filename)
	if err := os.WriteFile(dstPath, data, 0o644); err != nil {
		slog.Error("failed to write uploaded icon", "path", dstPath, "err", err)
		http.Error(w, "Failed to save uploaded icon", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintf(w, "/uploads/%s", filename)
}

func (h *Handler) CleanupUnusedIcons(ctx context.Context) {
	uploadsDir := filepath.Join(h.dataDir, "uploads")
	files, err := os.ReadDir(uploadsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		slog.Error("failed to read uploads dir for cleanup", "dir", uploadsDir, "err", err)
		return
	}

	activeIcons, err := h.db.ActiveUploadIcons(ctx)
	if err != nil {
		slog.Error("failed to query active icon sources for cleanup", "err", err)
		return
	}

	now := time.Now()
	for _, file := range files {
		if file.IsDir() {
			continue
		}
		filename := file.Name()
		if _, ok := activeIcons[filename]; ok {
			continue
		}
		info, err := file.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) < h.iconGracePeriod {
			continue
		}

		filePath := filepath.Join(uploadsDir, filename)
		slog.Info("deleting unused icon file", "path", filePath)
		if err := os.Remove(filePath); err != nil && !os.IsNotExist(err) {
			slog.Error("failed to delete unused icon file", "path", filePath, "err", err)
		}
	}
}
