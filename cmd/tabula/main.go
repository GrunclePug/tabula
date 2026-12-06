package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/grunclepug/tabula/internal/database"
	"github.com/grunclepug/tabula/internal/server"
	"github.com/joho/godotenv"
)

var Version = "dev"

func main() {
	fs := flag.NewFlagSet("tabula", flag.ContinueOnError)
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		os.Exit(2)
	}
	if *showVersion {
		fmt.Println(Version)
		return
	}

	slog.Info("starting tabula", "version", Version)

	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Error("failed to load .env file; check syntax and permissions")
		os.Exit(1)
	}

	docsRoot := os.Getenv("TABULA_DOCS_ROOT")
	if docsRoot == "" {
		slog.Error("TABULA_DOCS_ROOT environment variable is required")
		os.Exit(1)
	}

	docsRootAbs, err := filepath.Abs(docsRoot)
	if err != nil {
		slog.Error("TABULA_DOCS_ROOT could not be resolved", "path", docsRoot, "err", err)
		os.Exit(1)
	}
	docsRootResolved, err := filepath.EvalSymlinks(docsRootAbs)
	if err != nil {
		slog.Error("TABULA_DOCS_ROOT is not a valid directory", "path", docsRoot)
		os.Exit(1)
	}
	if stat, err := os.Stat(docsRootResolved); err != nil || !stat.IsDir() {
		slog.Error("TABULA_DOCS_ROOT is not a valid directory", "path", docsRoot)
		os.Exit(1)
	}
	docsRoot = docsRootResolved

	dataDir := os.Getenv("TABULA_DATA_DIR")
	if dataDir == "" {
		dataDir = "."
	}

	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		slog.Error("failed to create TABULA_DATA_DIR", "dir", dataDir, "err", err)
		os.Exit(1)
	}

	dbPath := os.Getenv("DB_PATH")
	if dbPath == "" {
		dbPath = filepath.Join(dataDir, "tabula.db")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := database.New(ctx, dbPath)
	if err != nil {
		slog.Error("failed to initialize database", "path", dbPath, "err", err)
		os.Exit(1)
	}
	defer func() {
		if err := db.Close(); err != nil {
			slog.Error("failed to close database", "err", err)
		}
	}()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	addr := ":" + port

	srv := server.New(db, docsRoot, dataDir, Version)
	slog.Info("server listening", "addr", addr)
	if err := srv.Start(ctx, addr); err != nil {
		slog.Error("server failed", "err", err)
		os.Exit(1)
	}
}
