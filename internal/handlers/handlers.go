package handlers

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/grunclepug/tabula/internal/database"
	"github.com/grunclepug/tabula/web"
)

type Handler struct {
	db              *database.DB
	docsRoot        string
	dataDir         string
	version         string
	iconGracePeriod time.Duration
	tmpl            *template.Template
}

func New(db *database.DB, docsRoot, dataDir, version string) *Handler {
	tmpl := template.Must(template.ParseFS(web.FS, "templates/*.html"))
	return &Handler{
		db:              db,
		docsRoot:        resolveDocsRoot(docsRoot),
		dataDir:         dataDir,
		version:         version,
		iconGracePeriod: defaultIconCleanupGrace,
		tmpl:            tmpl,
	}
}

func (h *Handler) render(w http.ResponseWriter, name string, data any, extraHeaders ...[2]string) {
	var buf bytes.Buffer
	if err := h.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		slog.Error("failed to render template", "template", name, "err", err)
		http.Error(w, "Failed to render response", http.StatusInternalServerError)
		return
	}
	for _, hdr := range extraHeaders {
		w.Header().Set(hdr[0], hdr[1])
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

func parsePositiveID(raw string) (int, error) {
	id, err := strconv.Atoi(raw)
	if err != nil || id <= 0 {
		return 0, errors.New("invalid id")
	}
	return id, nil
}

func (h *Handler) Index(w http.ResponseWriter, r *http.Request) {
	groups, err := h.db.GetGroups(r.Context())
	if err != nil {
		slog.Error("failed to load groups", "err", err)
		http.Error(w, "Failed to load dashboard data", http.StatusInternalServerError)
		return
	}

	for i := range groups {
		groups[i].Editable = false
		for j := range groups[i].Nodes {
			groups[i].Nodes[j].Editable = false
		}
	}

	data := struct {
		Version  string
		Groups   []database.Group
		Editable bool
	}{
		Version:  h.version,
		Groups:   groups,
		Editable: false,
	}

	h.render(w, "index.html", data)
}

func (h *Handler) Manage(w http.ResponseWriter, r *http.Request) {
	groups, err := h.db.GetGroups(r.Context())
	if err != nil {
		slog.Error("failed to load groups for management", "err", err)
		http.Error(w, "Failed to load dashboard data", http.StatusInternalServerError)
		return
	}

	for i := range groups {
		groups[i].Editable = true
		for j := range groups[i].Nodes {
			groups[i].Nodes[j].Editable = true
		}
	}

	data := struct {
		Version  string
		Groups   []database.Group
		Editable bool
	}{
		Version:  h.version,
		Groups:   groups,
		Editable: true,
	}

	h.render(w, "index.html", data)
}

func (h *Handler) CreateGroup(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = "New Group"
	}

	group, err := h.db.CreateGroup(r.Context(), name)
	if err != nil {
		slog.Error("failed to create group", "err", err)
		http.Error(w, "Failed to create group", http.StatusInternalServerError)
		return
	}
	group.Editable = true

	h.render(w, "group", group)
}

func (h *Handler) ToggleGroupCollapse(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}

	group, err := h.db.ToggleGroupCollapse(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Group not found", http.StatusNotFound)
			return
		}
		slog.Error("failed to toggle group collapse", "group_id", id, "err", err)
		http.Error(w, "Failed to update group state", http.StatusInternalServerError)
		return
	}

	manage := r.URL.Query().Get("manage") == "true"
	group.Editable = manage
	for i := range group.Nodes {
		group.Nodes[i].Editable = manage
	}

	h.render(w, "group_content", group)
}

func (h *Handler) DeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}

	if err := h.db.DeleteGroup(r.Context(), id); err != nil {
		slog.Error("failed to delete group", "group_id", id, "err", err)
		http.Error(w, "Failed to delete group", http.StatusInternalServerError)
		return
	}

	h.CleanupUnusedIcons(r.Context())
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) GetNode(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid node ID", http.StatusBadRequest)
		return
	}

	node, err := h.db.GetNode(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Node not found", http.StatusNotFound)
			return
		}
		slog.Error("failed to get node", "node_id", id, "err", err)
		http.Error(w, "Failed to load node", http.StatusInternalServerError)
		return
	}
	node.Editable = true
	h.render(w, "node", node)
}

func (h *Handler) NewNodeForm(w http.ResponseWriter, r *http.Request) {
	groupID, err := parsePositiveID(r.URL.Query().Get("group_id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}

	node := database.Node{
		GroupID: groupID,
	}

	h.render(w, "node_form", node)
}

func (h *Handler) CreateNode(w http.ResponseWriter, r *http.Request) {
	groupID, err := parsePositiveID(r.FormValue("group_id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}

	n := database.Node{
		GroupID:     groupID,
		Name:        strings.TrimSpace(r.FormValue("name")),
		ServiceURL:  strings.TrimSpace(r.FormValue("service_url")),
		Description: strings.TrimSpace(r.FormValue("description")),
		RepoURL:     strings.TrimSpace(r.FormValue("repo_url")),
		DocsPath:    strings.TrimSpace(r.FormValue("docs_path")),
		IconSource:  strings.TrimSpace(r.FormValue("icon_source")),
		HealthCheck: r.FormValue("health_check") == "true",
		IconType:    "url",
	}
	if n.Name == "" || n.ServiceURL == "" {
		http.Error(w, "Name and service URL are required", http.StatusBadRequest)
		return
	}

	node, err := h.db.CreateNode(r.Context(), n)
	if err != nil {
		slog.Error("failed to create node", "group_id", groupID, "err", err)
		http.Error(w, "Failed to create service node", http.StatusInternalServerError)
		return
	}
	node.Editable = true

	h.render(w, "node", node, [2]string{"HX-Trigger", "closeModal"})
}

func (h *Handler) EditNodeForm(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid node ID", http.StatusBadRequest)
		return
	}

	node, err := h.db.GetNode(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Node not found", http.StatusNotFound)
			return
		}
		slog.Error("failed to load edit form", "node_id", id, "err", err)
		http.Error(w, "Failed to load node", http.StatusInternalServerError)
		return
	}
	h.render(w, "node_form", node)
}

func (h *Handler) UpdateNode(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid node ID", http.StatusBadRequest)
		return
	}

	n := database.Node{
		ID:          id,
		Name:        strings.TrimSpace(r.FormValue("name")),
		ServiceURL:  strings.TrimSpace(r.FormValue("service_url")),
		Description: strings.TrimSpace(r.FormValue("description")),
		RepoURL:     strings.TrimSpace(r.FormValue("repo_url")),
		DocsPath:    strings.TrimSpace(r.FormValue("docs_path")),
		IconSource:  strings.TrimSpace(r.FormValue("icon_source")),
		HealthCheck: r.FormValue("health_check") == "true",
	}
	if n.Name == "" || n.ServiceURL == "" {
		http.Error(w, "Name and service URL are required", http.StatusBadRequest)
		return
	}

	node, err := h.db.UpdateNode(r.Context(), n)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Node not found", http.StatusNotFound)
			return
		}
		slog.Error("failed to update node", "node_id", id, "err", err)
		http.Error(w, "Failed to save node changes", http.StatusInternalServerError)
		return
	}

	h.CleanupUnusedIcons(r.Context())
	node.Editable = true

	h.render(w, "node", node, [2]string{"HX-Trigger", "closeModal"})
}

func (h *Handler) DeleteNode(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid node ID", http.StatusBadRequest)
		return
	}

	if err := h.db.DeleteNode(r.Context(), id); err != nil {
		slog.Error("failed to delete node", "node_id", id, "err", err)
		http.Error(w, "Failed to delete node", http.StatusInternalServerError)
		return
	}

	h.CleanupUnusedIcons(r.Context())
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) EditGroupNameForm(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}

	group, err := h.db.GetGroup(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Group not found", http.StatusNotFound)
			return
		}
		slog.Error("failed to get group for renaming", "group_id", id, "err", err)
		http.Error(w, "Failed to load group", http.StatusInternalServerError)
		return
	}
	h.render(w, "group_name_form", group)
}

func (h *Handler) GetGroupName(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}

	group, err := h.db.GetGroup(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Group not found", http.StatusNotFound)
			return
		}
		slog.Error("failed to get group name", "group_id", id, "err", err)
		http.Error(w, "Failed to load group", http.StatusInternalServerError)
		return
	}
	h.render(w, "group_name_span", group)
}

func (h *Handler) UpdateGroupName(w http.ResponseWriter, r *http.Request) {
	id, err := parsePositiveID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "Invalid group ID", http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "Group name cannot be empty", http.StatusBadRequest)
		return
	}

	if err := h.db.RenameGroup(r.Context(), id, name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Group not found", http.StatusNotFound)
			return
		}
		slog.Error("failed to rename group", "group_id", id, "err", err)
		http.Error(w, "Failed to update group name", http.StatusInternalServerError)
		return
	}

	group := database.Group{
		ID:   id,
		Name: name,
	}
	h.render(w, "group_name_span", group)
}

func (h *Handler) SaveLayout(w http.ResponseWriter, r *http.Request) {
	var updates []database.LayoutUpdate
	if err := json.NewDecoder(r.Body).Decode(&updates); err != nil {
		http.Error(w, "Invalid JSON payload", http.StatusBadRequest)
		return
	}

	if err := h.db.SaveLayout(r.Context(), updates); err != nil {
		slog.Error("failed to save layout", "err", err)
		http.Error(w, "Failed to save canvas layout", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *Handler) ReorderNodes(w http.ResponseWriter, r *http.Request) {
	var updates []database.NodeReorderUpdate
	if err := json.NewDecoder(r.Body).Decode(&updates); err != nil {
		http.Error(w, "Invalid JSON payload", http.StatusBadRequest)
		return
	}

	if err := h.db.ReorderNodes(r.Context(), updates); err != nil {
		slog.Error("failed to reorder nodes", "err", err)
		http.Error(w, "Failed to save node order", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}
