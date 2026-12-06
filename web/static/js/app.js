(() => {
    "use strict";

    const GRID_SIZE = 20;
    let errorBannerTimer = null;

    function snap(val) {
        return Math.round(val / GRID_SIZE) * GRID_SIZE;
    }

    function showBanner(message, isError = true) {
        const banner = document.getElementById("status-banner");
        if (!banner) return;

        banner.textContent = message;
        banner.classList.remove("hidden", "bg-red-950/95", "border-red-700", "text-red-200", "bg-emerald-950/95", "border-emerald-700", "text-emerald-200");
        if (isError) {
            banner.classList.add("bg-red-950/95", "border-red-700", "text-red-200");
        } else {
            banner.classList.add("bg-emerald-950/95", "border-emerald-700", "text-emerald-200");
        }

        clearTimeout(errorBannerTimer);
        errorBannerTimer = setTimeout(() => {
            banner.classList.add("hidden");
        }, 4000);
    }

    function resolveCtxTarget(ctx) {
        if (!ctx) return null;
        if (ctx.target instanceof Element) return ctx.target;
        if (typeof ctx.target === "string") return document.querySelector(ctx.target);
        return null;
    }

    function closeModalById(id) {
        const modal = document.getElementById(id);
        if (modal) modal.remove();
    }

    function uploadIconBlob(blob, filename, formEl) {
        const formData = new FormData();
        formData.append("icon", blob, filename);

        return fetch("/upload/icon", {
            method: "POST",
            body: formData,
        })
            .then((res) => {
                if (!res.ok) {
                    return res.text().then((txt) => {
                        throw new Error(txt.trim() || `HTTP ${res.status}`);
                    });
                }
                return res.text();
            })
            .then((url) => {
                const targetInput = formEl?.querySelector('input[name="icon_source"]');
                if (targetInput) targetInput.value = url;
            });
    }

    function pasteIconFromClipboard(buttonEl) {
        if (!navigator.clipboard || !navigator.clipboard.read) {
            showBanner("Clipboard read API requires localhost or HTTPS. Focus the icon field and press Ctrl+V instead.");
            return;
        }

        const formEl = buttonEl.closest("form");
        navigator.clipboard
            .read()
            .then((items) => {
                for (const item of items) {
                    for (const type of item.types) {
                        if (type.startsWith("image/")) {
                            return item.getType(type).then((blob) =>
                                uploadIconBlob(blob, "clipboard.png", formEl).catch((err) => {
                                    showBanner("Clipboard upload failed: " + err.message);
                                })
                            );
                        }
                    }
                }
                showBanner("No image found on clipboard.");
            })
            .catch((err) => {
                showBanner("Failed to read clipboard: " + err.message);
            });
    }

    function saveLayout() {
        const groups = Array.from(document.querySelectorAll(".group-container")).map((el) => ({
            id: parseInt(el.dataset.id, 10),
            pos_x: parseInt(el.style.left, 10) || 0,
            pos_y: parseInt(el.style.top, 10) || 0,
            width: parseInt(el.style.width, 10) || 300,
            height: parseInt(el.style.height, 10) || 200,
        }));

        fetch("/layout/save", {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(groups),
        })
            .then((res) => {
                if (res.ok) {
                    showBanner("Layout saved.", false);
                } else {
                    showBanner("Failed to save layout.");
                }
            })
            .catch(() => {
                showBanner("Failed to save layout.");
            });
    }

    function getDragAfterElement(container, x, y) {
        const draggableElements = [...container.querySelectorAll(".node-card:not(.opacity-40)")];

        return draggableElements.reduce(
            (closest, child) => {
                const box = child.getBoundingClientRect();
                const dx = x - (box.left + box.width / 2);
                const dy = y - (box.top + box.height / 2);
                const distance = Math.sqrt(dx * dx + dy * dy);

                if (distance < closest.offset) {
                    return { offset: distance, element: child };
                }
                return closest;
            },
            { offset: Number.POSITIVE_INFINITY, element: null }
        ).element;
    }

    function saveNodeOrders() {
        const updates = [];
        document.querySelectorAll('[id^="nodes-container-"]').forEach((container) => {
            const groupId = parseInt(container.id.replace("nodes-container-", ""), 10);
            container.querySelectorAll(".node-card").forEach((card) => {
                updates.push({
                    id: parseInt(card.dataset.id, 10),
                    group_id: groupId,
                });
            });
        });

        fetch("/nodes/reorder", {
            method: "PUT",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(updates),
        })
            .then((res) => {
                if (!res.ok) {
                    showBanner("Failed to save node order.");
                }
            })
            .catch(() => {
                showBanner("Failed to save node order.");
            });
    }

    function initCanvasEditing(canvas) {
        let draggedGroup = null;
        let resizedGroup = null;
        let startX = 0;
        let startY = 0;
        let startW = 0;
        let startH = 0;
        let initialMouseX = 0;
        let initialMouseY = 0;

        canvas.addEventListener("mousedown", (e) => {
            if (e.target.closest("input, button, a, form, [data-group-name-editor]")) {
                return;
            }

            const resizer = e.target.closest(".resizer");
            const handle = e.target.closest(".group-handle");

            if (resizer) {
                resizedGroup = resizer.closest(".group-container");
                initialMouseX = e.clientX;
                initialMouseY = e.clientY;
                startW = parseInt(window.getComputedStyle(resizedGroup).width, 10);
                startH = parseInt(window.getComputedStyle(resizedGroup).height, 10);
                e.preventDefault();
            } else if (handle) {
                draggedGroup = handle.closest(".group-container");
                initialMouseX = e.clientX;
                initialMouseY = e.clientY;
                startX = parseInt(window.getComputedStyle(draggedGroup).left, 10) || 0;
                startY = parseInt(window.getComputedStyle(draggedGroup).top, 10) || 0;
                document.querySelectorAll(".group-container").forEach((el) => {
                    el.style.zIndex = "1";
                });
                draggedGroup.style.zIndex = "10";
                e.preventDefault();
            }
        });

        document.addEventListener("mousemove", (e) => {
            if (draggedGroup) {
                const dx = e.clientX - initialMouseX;
                const dy = e.clientY - initialMouseY;
                draggedGroup.style.left = `${snap(startX + dx)}px`;
                draggedGroup.style.top = `${snap(startY + dy)}px`;
            } else if (resizedGroup) {
                const dx = e.clientX - initialMouseX;
                const dy = e.clientY - initialMouseY;
                resizedGroup.style.width = `${Math.max(200, snap(startW + dx))}px`;
                resizedGroup.style.height = `${Math.max(100, snap(startH + dy))}px`;
            }
        });

        document.addEventListener("mouseup", () => {
            draggedGroup = null;
            resizedGroup = null;
        });

        // Node drag-and-drop reordering and cross-group transfer.
        let draggedNode = null;
        let originContainer = null;
        let originNextSibling = null;
        let originGroupId = "";
        let didDrop = false;

        document.addEventListener("dragstart", (e) => {
            const card = e.target.closest(".node-card");
            if (card) {
                draggedNode = card;
                originContainer = card.parentElement;
                originNextSibling = card.nextElementSibling;
                originGroupId = card.dataset.groupId || "";
                didDrop = false;
                card.classList.add("opacity-40");
                e.dataTransfer.setData("text/plain", card.dataset.id || "");
                e.dataTransfer.effectAllowed = "move";
            }
        });

        document.addEventListener("drop", (e) => {
            const container = e.target.closest('[id^="nodes-container-"]');
            if (container && draggedNode) {
                e.preventDefault();
                didDrop = true;
                saveNodeOrders();
            }
        });

        document.addEventListener("dragend", () => {
            if (draggedNode) {
                draggedNode.classList.remove("opacity-40");
                if (!didDrop && originContainer) {
                    if (originNextSibling && originNextSibling.parentElement === originContainer) {
                        originContainer.insertBefore(draggedNode, originNextSibling);
                    } else {
                        originContainer.appendChild(draggedNode);
                    }
                    draggedNode.dataset.groupId = originGroupId;
                }
                draggedNode = null;
                originContainer = null;
                originNextSibling = null;
                originGroupId = "";
                didDrop = false;
            }
        });

        document.addEventListener("dragover", (e) => {
            const container = e.target.closest('[id^="nodes-container-"]');
            if (container && draggedNode) {
                e.preventDefault();
                e.dataTransfer.dropEffect = "move";
                const afterElement = getDragAfterElement(container, e.clientX, e.clientY);
                if (afterElement == null) {
                    container.appendChild(draggedNode);
                } else {
                    container.insertBefore(draggedNode, afterElement);
                }
                draggedNode.dataset.groupId = container.id.replace("nodes-container-", "");
            }
        });
    }

    document.addEventListener("DOMContentLoaded", () => {
        const canvas = document.getElementById("canvas");
        if (canvas && canvas.dataset.editable === "true") {
            initCanvasEditing(canvas);
        }
    });

    // Server-triggered modal close via HX-Trigger: closeModal.
    document.addEventListener("closeModal", () => {
        closeModalById("node-form-modal");
    });

    function dismissAutocomplete(results, input) {
        if (input) {
            input.dataset.dismissed = "true";
            if (window.htmx?.trigger) {
                window.htmx.trigger(input, "htmx:abort");
            }
        }
        if (results) {
            results.classList.add("hidden");
        }
    }

    // htmx 4 lifecycle hooks (htmx:phase:action event naming).
    document.addEventListener("htmx:before:request", (e) => {
        const source = e.detail?.ctx?.sourceElement;
        if (source?.hasAttribute?.("data-docs-input") && source.dataset.dismissed === "true") {
            e.preventDefault();
        }
    });

    document.addEventListener("htmx:after:swap", (e) => {
        const target = resolveCtxTarget(e.detail?.ctx);
        if (target && target.hasAttribute("data-autocomplete-results")) {
            const input = target.closest("div")?.querySelector("[data-docs-input]");
            const shouldShow =
                target.children.length > 0 &&
                input &&
                document.activeElement === input &&
                input.dataset.dismissed !== "true" &&
                input.value.trim() !== "";
            target.classList.toggle("hidden", !shouldShow);
        }
    });

    document.addEventListener("htmx:after:request", (e) => {
        const ctx = e.detail?.ctx;
        const source = ctx?.sourceElement;
        if (
            source instanceof HTMLFormElement &&
            source.hasAttribute("data-reset-on-success") &&
            ctx.response?.status >= 200 &&
            ctx.response?.status < 300
        ) {
            source.reset();
        }
    });

    document.addEventListener("htmx:response:error", (e) => {
        const ctx = e.detail?.ctx;
        const status = ctx?.response?.status;
        const text = (ctx?.text || "").trim();
        const message = text || (status ? `Request failed (HTTP ${status}).` : "Request failed.");
        showBanner(message);
    });

    document.addEventListener("htmx:error", (e) => {
        const err = e.detail?.error;
        showBanner(err?.message ? `Network error: ${err.message}` : "Network request failed.");
    });

    // Delegated UI interactions (zero inline event handlers).
    document.addEventListener("click", (e) => {
        const closeBtn = e.target.closest("[data-close-modal]");
        if (closeBtn) {
            closeModalById(closeBtn.dataset.closeModal);
            return;
        }

        const saveBtn = e.target.closest('[data-action="save-layout"]');
        if (saveBtn) {
            saveLayout();
            return;
        }

        const uploadBtn = e.target.closest('[data-action="upload-icon"]');
        if (uploadBtn) {
            const fileInput = uploadBtn.closest("div")?.querySelector(".file-upload-input");
            fileInput?.click();
            return;
        }

        const pasteBtn = e.target.closest('[data-action="paste-icon"]');
        if (pasteBtn) {
            pasteIconFromClipboard(pasteBtn);
            return;
        }

        const docItem = e.target.closest("[data-doc-path]");
        if (docItem) {
            const results = docItem.closest("[data-autocomplete-results]");
            const input = results?.closest("div")?.querySelector("[data-docs-input]");
            if (input) {
                input.value = docItem.dataset.docPath || "";
            }
            dismissAutocomplete(results, input);
            if (results) {
                results.replaceChildren();
            }
            return;
        }

        // Hide open autocomplete lists when clicking outside.
        document.querySelectorAll("[data-autocomplete-results]").forEach((results) => {
            const input = results.closest("div")?.querySelector("[data-docs-input]");
            if (!results.contains(e.target) && e.target !== input) {
                dismissAutocomplete(results, input);
            }
        });
    });

    document.addEventListener("input", (e) => {
        const input = e.target.closest("[data-docs-input]");
        if (!input) return;
        delete input.dataset.dismissed;
        if (input.value.trim() === "") {
            const targetId = input.dataset.resultsTarget;
            const results = targetId ? document.getElementById(targetId) : null;
            if (results) {
                results.classList.add("hidden");
                results.replaceChildren();
            }
        }
    });

    document.addEventListener("focusin", (e) => {
        const input = e.target.closest("[data-docs-input]");
        if (!input) return;
        delete input.dataset.dismissed;
        const targetId = input.dataset.resultsTarget;
        const results = targetId ? document.getElementById(targetId) : null;
        if (results && results.children.length > 0 && input.value.trim() !== "") {
            results.classList.remove("hidden");
        }
    });

    document.addEventListener("change", (e) => {
        const fileInput = e.target.closest(".file-upload-input");
        if (!fileInput) return;
        const file = fileInput.files?.[0];
        if (!file) return;

        uploadIconBlob(file, file.name || "upload.png", fileInput.closest("form")).catch((err) => {
            showBanner("Upload failed: " + err.message);
        });
    });

    document.addEventListener("paste", (e) => {
        const iconInput = e.target.closest("[data-icon-input]");
        if (!iconInput) return;
        const items = (e.clipboardData || window.clipboardData)?.items;
        if (!items) return;

        for (const item of items) {
            if (item.kind === "file" && item.type.startsWith("image/")) {
                const blob = item.getAsFile();
                if (blob) {
                    e.preventDefault();
                    uploadIconBlob(blob, "clipboard.png", iconInput.closest("form")).catch((err) => {
                        showBanner("Clipboard upload failed: " + err.message);
                    });
                }
                break;
            }
        }
    });

    document.addEventListener("keydown", (e) => {
        if (e.key === "Escape") {
            closeModalById("node-form-modal");
            closeModalById("docs-modal");
        }
    });
})();
