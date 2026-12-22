package backend

import (
	"context"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"llm_proxy/config"
	"llm_proxy/models"
)

const (
	// modelListTTL is how long a fetched set of live model lists is reused.
	modelListTTL = 10 * time.Second
	// modelListMissRefresh: on a lookup miss, refetch if the cached lists
	// are older than this. Keeps repeated requests for an unknown model
	// from hammering the backends.
	modelListMissRefresh = 2 * time.Second
	// modelListTimeout bounds one backend's model list fetch.
	modelListTimeout = 5 * time.Second
)

// NamedBackend is a backend together with its config name and type.
type NamedBackend struct {
	Name    string
	Type    string
	Backend Backend
	// Allowed, if non-nil, is the set of model names that may be listed
	// and routed to by name. Aliases are not restricted by it.
	Allowed map[string]bool
}

// allows reports whether model may be listed and routed to by name.
func (b NamedBackend) allows(model string) bool {
	return b.Allowed == nil || b.Allowed[model]
}

// Target is where a request for a model name is sent.
type Target struct {
	Backend     Backend
	BackendName string
	BackendType string
	// Model is the upstream model name to send to the backend.
	Model string
	// Alias is the alias the client used, or "" for a real model name.
	Alias string
}

// ModelNotFoundError reports a model name that is neither an alias nor
// served by any backend right now.
type ModelNotFoundError struct {
	Model string
}

func (e *ModelNotFoundError) Error() string {
	return fmt.Sprintf("model not found: %q is not an alias, and no backend is serving it or allows it", e.Model)
}

// Router resolves requested model names to backends and merges the
// backends' model lists.
type Router struct {
	backends []NamedBackend // config order
	byName   map[string]NamedBackend
	aliases  map[string]config.AliasConfig

	now func() time.Time

	mu         sync.Mutex
	live       map[string][]models.ModelInfo // backend name -> live models
	liveErrs   map[string]error              // backend name -> last list error
	fetchedAt  time.Time
	refreshing bool // a background refresh is running

	// refreshDone, if set, is called when a background refresh finishes.
	// Tests use it to wait for refreshes.
	refreshDone func()
}

// NewRouter creates a router over backends in priority order. Every alias
// must name one of the backends.
func NewRouter(backends []NamedBackend, aliases map[string]config.AliasConfig) (*Router, error) {
	r := &Router{
		backends: backends,
		byName:   make(map[string]NamedBackend, len(backends)),
		aliases:  aliases,
		now:      time.Now,
	}
	for _, b := range backends {
		r.byName[b.Name] = b
	}
	for name, a := range aliases {
		if _, ok := r.byName[a.Backend]; !ok {
			return nil, fmt.Errorf("alias %q: unknown backend %q", name, a.Backend)
		}
	}
	return r, nil
}

// NewRouterFromConfig builds the configured backends and a router over them.
func NewRouterFromConfig(cfg *config.Config) (*Router, error) {
	backends := make([]NamedBackend, 0, len(cfg.BackendOrder))
	for _, name := range cfg.BackendOrder {
		bc := cfg.Backends[name]
		var b Backend
		switch bc.Type {
		case config.BackendTypeOpenAI:
			b = NewOpenAIBackend(bc.Endpoint, bc.Timeout)
		case config.BackendTypeOllama:
			b = NewOllamaBackend(bc.Endpoint, bc.Timeout)
		default:
			return nil, fmt.Errorf("backend %q: invalid type %q", name, bc.Type)
		}
		nb := NamedBackend{Name: name, Type: bc.Type, Backend: b}
		if bc.AllowedModels != nil {
			nb.Allowed = make(map[string]bool, len(bc.AllowedModels))
			for _, m := range bc.AllowedModels {
				nb.Allowed[m] = true
			}
		}
		backends = append(backends, nb)
	}
	return NewRouter(backends, cfg.Aliases)
}

// Resolve finds where a request for model should go. Aliases win over real
// model names. A real name goes to the first backend, in config order,
// currently serving it and allowing it (see NamedBackend.Allowed). There is no fallback: a name nobody serves is a
// *ModelNotFoundError.
func (r *Router) Resolve(ctx context.Context, model string) (Target, error) {
	if a, ok := r.aliases[model]; ok {
		b := r.byName[a.Backend]
		return Target{Backend: b.Backend, BackendName: b.Name, BackendType: b.Type, Model: a.Model, Alias: model}, nil
	}

	if t, ok := r.findLive(r.cachedModels(ctx), model); ok {
		return t, nil
	}
	// The model may have been started since the lists were fetched.
	if t, ok := r.findLive(r.freshModels(ctx, modelListMissRefresh), model); ok {
		return t, nil
	}
	return Target{}, &ModelNotFoundError{Model: model}
}

func (r *Router) findLive(live map[string][]models.ModelInfo, model string) (Target, bool) {
	for _, b := range r.backends {
		if !b.allows(model) {
			continue
		}
		if _, ok := findModel(live[b.Name], model); ok {
			return Target{Backend: b.Backend, BackendName: b.Name, BackendType: b.Type, Model: model}, true
		}
	}
	return Target{}, false
}

// ListModels returns live aliases first (sorted by name), then every model
// currently served and allowed, in backend order. An alias whose target
// isn't being served is left out; aliases ignore allowed_models. A name served by several backends is listed once.
// Backends that can't be reached contribute nothing.
func (r *Router) ListModels(ctx context.Context) (models.ModelsResponse, error) {
	live := r.cachedModels(ctx)

	var out []models.ModelInfo
	seen := make(map[string]bool)

	aliasNames := make([]string, 0, len(r.aliases))
	for name := range r.aliases {
		aliasNames = append(aliasNames, name)
	}
	sort.Strings(aliasNames)
	for _, name := range aliasNames {
		a := r.aliases[name]
		info, ok := findModel(live[a.Backend], a.Model)
		if !ok {
			continue
		}
		info.Name, info.Model = name, name
		if info.OpenAI != nil {
			openAI := *info.OpenAI
			openAI.ID = name
			info.OpenAI = &openAI
		}
		out = append(out, info)
		seen[name] = true
	}

	for _, b := range r.backends {
		for _, info := range live[b.Name] {
			name := modelName(info)
			if seen[name] || !b.allows(name) {
				continue
			}
			seen[name] = true
			out = append(out, info)
		}
	}

	return models.ModelsResponse{Models: out}, nil
}

// ShowModel resolves model and asks its backend for details.
func (r *Router) ShowModel(ctx context.Context, model string) (models.ShowResponse, error) {
	t, err := r.Resolve(ctx, model)
	if err != nil {
		return models.ShowResponse{}, err
	}
	return t.Backend.ShowModel(ctx, t.Model)
}

// cachedModels returns the cached model lists without waiting on the
// backends, unless nothing has been fetched yet. Lists older than
// modelListTTL are refreshed in the background, so a backend that is
// switched off doesn't stall requests every time the cache expires.
func (r *Router) cachedModels(ctx context.Context) map[string][]models.ModelInfo {
	r.mu.Lock()
	if r.live == nil {
		r.mu.Unlock()
		return r.freshModels(ctx, modelListTTL)
	}
	live := r.live
	if r.now().Sub(r.fetchedAt) >= modelListTTL && !r.refreshing {
		r.refreshing = true
		go r.backgroundRefresh(ctx)
	}
	r.mu.Unlock()
	return live
}

func (r *Router) backgroundRefresh(ctx context.Context) {
	live, errs := r.fetchAll(ctx)

	r.mu.Lock()
	r.live, r.liveErrs = live, errs
	r.fetchedAt = r.now()
	r.refreshing = false
	done := r.refreshDone
	r.mu.Unlock()

	if done != nil {
		done()
	}
}

// freshModels returns model lists no older than maxAge, fetching them and
// waiting for the result if needed.
func (r *Router) freshModels(ctx context.Context, maxAge time.Duration) map[string][]models.ModelInfo {
	r.mu.Lock()
	if r.live != nil && r.now().Sub(r.fetchedAt) < maxAge {
		live := r.live
		r.mu.Unlock()
		return live
	}
	r.mu.Unlock()

	// Fetch without holding the lock, so cached readers aren't blocked.
	// Concurrent misses may fetch in parallel; that's harmless.
	live, errs := r.fetchAll(ctx)

	r.mu.Lock()
	r.live, r.liveErrs = live, errs
	r.fetchedAt = r.now()
	r.mu.Unlock()
	return live
}

func (r *Router) fetchAll(ctx context.Context) (map[string][]models.ModelInfo, map[string]error) {
	// Don't let one client hanging up leave everyone with empty cached lists.
	ctx = context.WithoutCancel(ctx)

	results := make([][]models.ModelInfo, len(r.backends))
	errs := make([]error, len(r.backends))
	var wg sync.WaitGroup
	for i, b := range r.backends {
		wg.Add(1)
		go func(i int, b NamedBackend) {
			defer wg.Done()
			fetchCtx, cancel := context.WithTimeout(ctx, modelListTimeout)
			defer cancel()
			resp, err := b.Backend.ListModels(fetchCtx)
			if err != nil {
				log.Printf("Backend %q: listing models failed: %v", b.Name, err)
				errs[i] = err
				return
			}
			results[i] = resp.Models
		}(i, b)
	}
	wg.Wait()

	live := make(map[string][]models.ModelInfo, len(r.backends))
	liveErrs := make(map[string]error)
	for i, b := range r.backends {
		live[b.Name] = results[i]
		if errs[i] != nil {
			liveErrs[b.Name] = errs[i]
		}
	}
	return live, liveErrs
}

func findModel(list []models.ModelInfo, name string) (models.ModelInfo, bool) {
	for _, info := range list {
		if info.Name == name || info.Model == name {
			return info, true
		}
	}
	return models.ModelInfo{}, false
}

func modelName(info models.ModelInfo) string {
	if info.Name != "" {
		return info.Name
	}
	return info.Model
}

// InventoryEntry describes one alias or one model a backend serves.
type InventoryEntry struct {
	// Name is what clients ask for: the alias, or the model's own name.
	Name        string
	Alias       bool
	BackendName string
	BackendType string
	// Model is the upstream model name.
	Model string
	// Live: for an alias, whether its target is currently being served.
	// Models in the inventory are always live.
	Live bool
	// Allowed is false for a model left out of its backend's allowed_models.
	// Such models are hidden and refused by name. Aliases are always allowed.
	Allowed bool
	// ShadowedBy names the earlier backend that serves the same model name,
	// so requests by name go there instead. Empty if this backend wins.
	ShadowedBy string
	// Info is the backend's own description of the model, if it's live.
	Info models.ModelInfo
}

// BackendStatus reports the outcome of the last model list fetch.
type BackendStatus struct {
	Name       string
	Type       string
	Reachable  bool
	Error      string
	ModelCount int
}

// Inventory is everything the router knows about aliases, models and
// backends, for display.
type Inventory struct {
	Aliases   []InventoryEntry // sorted by name
	Models    []InventoryEntry // backend order, then the backend's own order
	Backends  []BackendStatus  // config order
	FetchedAt time.Time
}

// Inventory returns every alias and every model each backend serves,
// including models hidden by allowed_models or shadowed by an earlier
// backend. It uses the cached model lists like ListModels does.
func (r *Router) Inventory(ctx context.Context) Inventory {
	live := r.cachedModels(ctx)
	r.mu.Lock()
	liveErrs := r.liveErrs
	fetchedAt := r.fetchedAt
	r.mu.Unlock()

	inv := Inventory{FetchedAt: fetchedAt}

	aliasNames := make([]string, 0, len(r.aliases))
	for name := range r.aliases {
		aliasNames = append(aliasNames, name)
	}
	sort.Strings(aliasNames)
	for _, name := range aliasNames {
		a := r.aliases[name]
		b := r.byName[a.Backend]
		info, ok := findModel(live[a.Backend], a.Model)
		inv.Aliases = append(inv.Aliases, InventoryEntry{
			Name: name, Alias: true, BackendName: b.Name, BackendType: b.Type,
			Model: a.Model, Live: ok, Allowed: true, Info: info,
		})
	}

	// The first backend that serves and allows a name wins requests for it.
	winner := make(map[string]string)
	for _, b := range r.backends {
		for _, info := range live[b.Name] {
			name := modelName(info)
			if _, taken := winner[name]; !taken && b.allows(name) {
				winner[name] = b.Name
			}
		}
	}

	for _, b := range r.backends {
		status := BackendStatus{Name: b.Name, Type: b.Type, Reachable: true, ModelCount: len(live[b.Name])}
		if err := liveErrs[b.Name]; err != nil {
			status.Reachable = false
			status.Error = err.Error()
		}
		inv.Backends = append(inv.Backends, status)

		for _, info := range live[b.Name] {
			name := modelName(info)
			entry := InventoryEntry{
				Name: name, BackendName: b.Name, BackendType: b.Type,
				Model: name, Live: true, Allowed: b.allows(name), Info: info,
			}
			if w, ok := winner[name]; ok && w != b.Name && entry.Allowed {
				entry.ShadowedBy = w
			}
			inv.Models = append(inv.Models, entry)
		}
	}
	return inv
}
