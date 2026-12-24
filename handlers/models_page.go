package handlers

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"llm_proxy/backend"
	"llm_proxy/config"
)

// InventorySource describes every alias, model and backend.
// *backend.Router implements it.
type InventorySource interface {
	Inventory(ctx context.Context) backend.Inventory
}

// ModelsPageHandler serves the /models web page.
type ModelsPageHandler struct {
	source InventorySource
	config *config.Config
}

// NewModelsPageHandler creates the /models page handler.
func NewModelsPageHandler(source InventorySource, cfg *config.Config) *ModelsPageHandler {
	return &ModelsPageHandler{source: source, config: cfg}
}

// modelsPageRow is one row of the models table.
type modelsPageRow struct {
	Name        string
	Alias       bool
	Backend     string
	BackendType string
	Upstream    string // aliases only
	Status      string
	StatusClass string // ok, hidden, shadowed, offline
	Context     int
	Family      string
	Params      string
	Quant       string
	Settings    []string

	// How to connect. Proxy* are empty when the proxy won't serve this
	// name (a hidden model). Ollama URLs are empty for OpenAI backends.
	ProxyModel   string
	ProxyOpenAI  string
	ProxyOllama  string
	ProxyNote    string
	DirectModel  string
	DirectOpenAI string
	DirectOllama string
	// CopyText is a plain-text summary for pasting into a coding agent.
	CopyText string
}

type modelsPageData struct {
	Rows      []modelsPageRow
	Backends  []backend.BackendStatus
	Aliases   int
	Listed    int
	Hidden    int
	FetchedAt string
}

func (h *ModelsPageHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data := h.pageData(h.source.Inventory(r.Context()), proxyBaseURL(r))

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.ExecuteTemplate(w, "models.html", data); err != nil {
		log.Printf("Error executing template: %v", err)
		http.Error(w, "Template error", http.StatusInternalServerError)
	}
}

// proxyBaseURL is the proxy's own address as the browser reached it.
func proxyBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p == "http" || p == "https" {
		scheme = p
	}
	return scheme + "://" + r.Host
}

func (h *ModelsPageHandler) pageData(inv backend.Inventory, proxyBase string) modelsPageData {
	data := modelsPageData{Backends: inv.Backends}
	if !inv.FetchedAt.IsZero() {
		data.FetchedAt = inv.FetchedAt.Local().Format(time.DateTime)
	}

	for _, e := range inv.Aliases {
		row := h.row(e)
		row.Upstream = e.Model
		if e.Live {
			row.Status, row.StatusClass = "Live", "ok"
		} else {
			row.Status, row.StatusClass = "Target not running", "offline"
		}
		h.connect(&row, e, proxyBase)
		data.Aliases++
		data.Rows = append(data.Rows, row)
	}

	for _, e := range inv.Models {
		row := h.row(e)
		switch {
		case !e.Allowed:
			row.Status, row.StatusClass = "Hidden (not in allowed_models)", "hidden"
			data.Hidden++
		case e.ShadowedBy != "":
			row.Status, row.StatusClass = fmt.Sprintf("Shadowed by %s", e.ShadowedBy), "shadowed"
			data.Listed++
		default:
			row.Status, row.StatusClass = "Listed", "ok"
			data.Listed++
		}
		h.connect(&row, e, proxyBase)
		data.Rows = append(data.Rows, row)
	}
	return data
}

func (h *ModelsPageHandler) row(e backend.InventoryEntry) modelsPageRow {
	row := modelsPageRow{
		Name:        e.Name,
		Alias:       e.Alias,
		Backend:     e.BackendName,
		BackendType: e.BackendType,
		Context:     e.Info.ContextLength,
		Family:      e.Info.Details.Family,
		Params:      e.Info.Details.ParameterSize,
		Quant:       e.Info.Details.QuantizationLevel,
	}
	if row.Context == 0 {
		row.Context = e.Info.Details.ContextLength
	}
	aliasName := ""
	if e.Alias {
		aliasName = e.Name
	}
	row.Settings = describeSettings(h.config.EffectiveSettings(e.BackendName, e.Model, aliasName))
	return row
}

// connect fills in how to reach a row's model through the proxy and
// directly, and the copyable summary.
func (h *ModelsPageHandler) connect(row *modelsPageRow, e backend.InventoryEntry, proxyBase string) {
	if e.Allowed {
		row.ProxyModel = e.Name
		row.ProxyOpenAI = proxyBase + "/v1"
		row.ProxyOllama = proxyBase
		if e.ShadowedBy != "" {
			row.ProxyNote = fmt.Sprintf("Through the proxy this name goes to backend %s, not %s.", e.ShadowedBy, e.BackendName)
		}
	} else {
		row.ProxyNote = "Not available through the proxy (not in this backend's allowed_models)."
	}

	direct := ""
	if b := h.config.Backends[e.BackendName]; b != nil {
		direct = b.PublicEndpoint
		if direct == "" {
			direct = b.Endpoint
		}
	}
	direct = strings.TrimRight(direct, "/")
	if direct != "" {
		row.DirectModel = e.Model
		row.DirectOpenAI = direct + "/v1"
		if e.BackendType == config.BackendTypeOllama {
			row.DirectOllama = direct
		}
	}

	row.CopyText = copyText(*row, e)
}

func copyText(row modelsPageRow, e backend.InventoryEntry) string {
	var b strings.Builder
	if row.Alias {
		fmt.Fprintf(&b, "Model %q: proxy alias for %q on backend %s (%s)\n", row.Name, e.Model, row.Backend, row.BackendType)
	} else {
		fmt.Fprintf(&b, "Model %q on backend %s (%s)\n", row.Name, row.Backend, row.BackendType)
	}
	if row.Context > 0 {
		fmt.Fprintf(&b, "Context length: %d tokens\n", row.Context)
	}
	b.WriteString("No API key needed (send any placeholder if a tool insists on one).\n")

	b.WriteString("\nThrough the LLM proxy (recommended):\n")
	if row.ProxyModel != "" {
		fmt.Fprintf(&b, "- OpenAI-compatible API: base URL %s, model %q\n", row.ProxyOpenAI, row.ProxyModel)
		fmt.Fprintf(&b, "- Ollama API: base URL %s, model %q\n", row.ProxyOllama, row.ProxyModel)
	}
	if row.ProxyNote != "" {
		fmt.Fprintf(&b, "- %s\n", row.ProxyNote)
	}
	if len(row.Settings) > 0 {
		fmt.Fprintf(&b, "- The proxy applies: %s\n", strings.Join(row.Settings, "; "))
	}

	if row.DirectOpenAI != "" {
		b.WriteString("\nDirect to the backend (bypasses the proxy, its logging and settings):\n")
		fmt.Fprintf(&b, "- OpenAI-compatible API: base URL %s, model %q\n", row.DirectOpenAI, row.DirectModel)
		if row.DirectOllama != "" {
			fmt.Fprintf(&b, "- Ollama API: base URL %s, model %q\n", row.DirectOllama, row.DirectModel)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
