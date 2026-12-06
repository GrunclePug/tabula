package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/grunclepug/tabula/internal/database"
	"github.com/grunclepug/tabula/internal/handlers"
	"github.com/grunclepug/tabula/web"
)

const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: http: data:"

type Server struct {
	mux      *http.ServeMux
	handler  *handlers.Handler
	db       *database.DB
	docsRoot string
	dataDir  string
	version  string
}

func New(db *database.DB, docsRoot, dataDir, version string) *Server {
	s := &Server{
		mux:      http.NewServeMux(),
		handler:  handlers.New(db, docsRoot, dataDir, version),
		db:       db,
		docsRoot: docsRoot,
		dataDir:  dataDir,
		version:  version,
	}
	s.routes()
	return s
}

func (s *Server) routes() {
	h := s.handler

	// Serve embedded static assets from web/static.
	staticFS, err := fs.Sub(web.FS, "static")
	if err != nil {
		panic(err)
	}
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))

	// Serve persistent dynamic uploads from dataDir/uploads.
	uploadsDir := filepath.Join(s.dataDir, "uploads")
	s.mux.Handle("GET /uploads/", http.StripPrefix("/uploads/", http.FileServer(http.Dir(uploadsDir))))

	// Routes.
	s.mux.HandleFunc("GET /{$}", h.Index)
	s.mux.HandleFunc("GET /manage", h.Manage)
	s.mux.HandleFunc("POST /groups", h.CreateGroup)
	s.mux.HandleFunc("GET /groups/{id}/edit-name", h.EditGroupNameForm)
	s.mux.HandleFunc("GET /groups/{id}/name", h.GetGroupName)
	s.mux.HandleFunc("PUT /groups/{id}/name", h.UpdateGroupName)
	s.mux.HandleFunc("PUT /groups/{id}/collapse", h.ToggleGroupCollapse)
	s.mux.HandleFunc("DELETE /groups/{id}", h.DeleteGroup)

	s.mux.HandleFunc("GET /nodes/{id}", h.GetNode)
	s.mux.HandleFunc("GET /nodes/new", h.NewNodeForm)
	s.mux.HandleFunc("POST /nodes", h.CreateNode)
	s.mux.HandleFunc("GET /nodes/{id}/edit", h.EditNodeForm)
	s.mux.HandleFunc("PUT /nodes/{id}", h.UpdateNode)
	s.mux.HandleFunc("DELETE /nodes/{id}", h.DeleteNode)

	s.mux.HandleFunc("GET /docs/autocomplete", h.DocsAutocomplete)
	s.mux.HandleFunc("GET /docs/view", h.DocsView)
	s.mux.HandleFunc("POST /upload/icon", h.UploadIcon)
	s.mux.HandleFunc("POST /layout/save", h.SaveLayout)
	s.mux.HandleFunc("PUT /nodes/reorder", h.ReorderNodes)
}

func (s *Server) Handler() http.Handler {
	return securityHeaders(s.mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", contentSecurityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) Start(ctx context.Context, addr string) error {
	s.handler.CleanupUnusedIcons(ctx)

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	httpServer := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown server: %w", err)
		}
		return <-errCh
	}
}
