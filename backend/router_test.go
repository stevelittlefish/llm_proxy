package backend

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"llm_proxy/config"
	"llm_proxy/models"
)

// fakeBackend serves a fixed, changeable model list.
type fakeBackend struct {
	mu        sync.Mutex
	models    []string
	listErr   error
	listCalls int
	shown     string
}

func (f *fakeBackend) setModels(names ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.models = names
}

func (f *fakeBackend) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listCalls
}

func (f *fakeBackend) ListModels(context.Context) (models.ModelsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.listErr != nil {
		return models.ModelsResponse{}, f.listErr
	}
	var resp models.ModelsResponse
	for _, name := range f.models {
		resp.Models = append(resp.Models, models.ModelInfo{
			Name:          name,
			Model:         name,
			ContextLength: 8192,
			OpenAI:        &models.OpenAIModelInfo{ID: name, Object: "model"},
		})
	}
	return resp, nil
}

func (f *fakeBackend) ShowModel(_ context.Context, model string) (models.ShowResponse, error) {
	f.shown = model
	return models.ShowResponse{Details: models.ModelDetails{ContextLength: 8192}}, nil
}

func (f *fakeBackend) Generate(context.Context, models.GenerateRequest) (<-chan models.GenerateResponse, *BackendMetadata, error) {
	return nil, nil, errors.New("not implemented")
}

func (f *fakeBackend) Chat(context.Context, models.ChatRequest) (<-chan models.ChatResponse, *BackendMetadata, error) {
	return nil, nil, errors.New("not implemented")
}

type routerFixture struct {
	router *Router
	a, b   *fakeBackend
	clock  *time.Time
}

// newRouterFixture makes a router over backends "a" (first) and "b", with a
// controllable clock.
func newRouterFixture(t *testing.T, aliases map[string]config.AliasConfig) routerFixture {
	t.Helper()
	a, b := &fakeBackend{}, &fakeBackend{}
	r, err := NewRouter([]NamedBackend{
		{Name: "a", Type: "openai", Backend: a},
		{Name: "b", Type: "ollama", Backend: b},
	}, aliases)
	if err != nil {
		t.Fatalf("NewRouter() error = %v", err)
	}
	clock := time.Unix(1000, 0)
	r.now = func() time.Time { return clock }
	return routerFixture{router: r, a: a, b: b, clock: &clock}
}

func (f routerFixture) advance(d time.Duration) { *f.clock = f.clock.Add(d) }

func TestRouterResolvesAlias(t *testing.T) {
	f := newRouterFixture(t, map[string]config.AliasConfig{
		"house": {Backend: "b", Model: "qwen4"},
	})

	got, err := f.router.Resolve(context.Background(), "house")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if got.Backend != f.b || got.BackendName != "b" || got.BackendType != "ollama" || got.Model != "qwen4" || got.Alias != "house" {
		t.Fatalf("Resolve() = %+v", got)
	}
	// Aliases are config, not discovery: no model lists needed.
	if f.a.calls() != 0 || f.b.calls() != 0 {
		t.Fatalf("alias resolution fetched model lists (%d, %d)", f.a.calls(), f.b.calls())
	}
}

func TestRouterAliasWinsOverRealModelName(t *testing.T) {
	f := newRouterFixture(t, map[string]config.AliasConfig{
		"gemma4": {Backend: "b", Model: "qwen4"},
	})
	f.a.setModels("gemma4")

	got, err := f.router.Resolve(context.Background(), "gemma4")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if got.BackendName != "b" || got.Model != "qwen4" {
		t.Fatalf("Resolve() = %+v, want alias target", got)
	}
}

func TestRouterResolvesRealModelName(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.a.setModels("gemma4")
	f.b.setModels("qwen4:8b")

	got, err := f.router.Resolve(context.Background(), "qwen4:8b")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if got.Backend != f.b || got.BackendName != "b" || got.Model != "qwen4:8b" || got.Alias != "" {
		t.Fatalf("Resolve() = %+v", got)
	}
}

func TestRouterFirstBackendWinsForDuplicateNames(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.a.setModels("qwen4")
	f.b.setModels("qwen4")

	got, err := f.router.Resolve(context.Background(), "qwen4")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if got.BackendName != "a" {
		t.Fatalf("Resolve() backend = %q, want a (first in config order)", got.BackendName)
	}
}

func TestRouterUnknownModelIsNotFound(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.a.setModels("gemma4")

	_, err := f.router.Resolve(context.Background(), "gemma4-31b")
	var notFound *ModelNotFoundError
	if !errors.As(err, &notFound) || notFound.Model != "gemma4-31b" {
		t.Fatalf("Resolve() error = %v, want ModelNotFoundError", err)
	}
}

func TestRouterSkipsBackendThatIsDown(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.a.listErr = errors.New("connection refused")
	f.b.setModels("qwen4")

	got, err := f.router.Resolve(context.Background(), "qwen4")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if got.BackendName != "b" {
		t.Fatalf("Resolve() backend = %q, want b", got.BackendName)
	}
}

func TestRouterCachesModelLists(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.a.setModels("gemma4")
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if _, err := f.router.Resolve(ctx, "gemma4"); err != nil {
			t.Fatalf("Resolve() error = %v", err)
		}
	}
	if f.a.calls() != 1 {
		t.Fatalf("ListModels calls = %d, want 1 (cached)", f.a.calls())
	}
}

// Once the cache is older than the TTL, requests are answered from the
// stale lists while a refresh runs in the background.
func TestRouterRefreshesStaleListsInBackground(t *testing.T) {
	f := newRouterFixture(t, nil)
	refreshed := make(chan struct{}, 1)
	f.router.refreshDone = func() { refreshed <- struct{}{} }
	f.a.setModels("gemma4")
	ctx := context.Background()

	if _, err := f.router.Resolve(ctx, "gemma4"); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}

	// Swap the model, and let the cache go stale.
	f.a.setModels("qwen4")
	f.advance(modelListTTL)

	// Served from the stale lists: the old model still resolves.
	if _, err := f.router.Resolve(ctx, "gemma4"); err != nil {
		t.Fatalf("Resolve(stale) error = %v", err)
	}
	select {
	case <-refreshed:
	case <-time.After(5 * time.Second):
		t.Fatal("background refresh did not run")
	}
	if f.a.calls() != 2 {
		t.Fatalf("ListModels calls = %d, want 2", f.a.calls())
	}

	// The refreshed lists are used from now on.
	got, err := f.router.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels() error = %v", err)
	}
	if len(got.Models) != 1 || got.Models[0].Name != "qwen4" {
		t.Fatalf("ListModels() after refresh = %+v", got.Models)
	}
}

func TestRouterRefetchesOnMissForNewlyStartedModel(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.a.setModels("gemma4")
	ctx := context.Background()

	if _, err := f.router.Resolve(ctx, "gemma4"); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}

	// Swap the model on the box, well inside the TTL.
	f.a.setModels("qwen4")
	f.advance(modelListMissRefresh)

	got, err := f.router.Resolve(ctx, "qwen4")
	if err != nil {
		t.Fatalf("Resolve() after swap error = %v", err)
	}
	if got.BackendName != "a" {
		t.Fatalf("Resolve() = %+v", got)
	}
}

func TestRouterMissDoesNotRefetchImmediately(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.a.setModels("gemma4")
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		if _, err := f.router.Resolve(ctx, "nope"); err == nil {
			t.Fatal("Resolve() error = nil, want not found")
		}
	}
	if f.a.calls() != 1 {
		t.Fatalf("ListModels calls = %d, want 1 (misses rate-limited)", f.a.calls())
	}
}

func TestRouterListModels(t *testing.T) {
	f := newRouterFixture(t, map[string]config.AliasConfig{
		"house":  {Backend: "a", Model: "gemma4"},
		"coding": {Backend: "b", Model: "qwen-coder"}, // not being served
		"fast":   {Backend: "b", Model: "qwen4:8b"},
	})
	f.a.setModels("gemma4", "qwen4:8b")
	f.b.setModels("qwen4:8b", "llama3")

	resp, err := f.router.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels() error = %v", err)
	}

	var names []string
	for _, m := range resp.Models {
		names = append(names, m.Name)
	}
	want := []string{"fast", "house", "gemma4", "qwen4:8b", "llama3"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("ListModels() names = %v, want %v", names, want)
	}

	house := resp.Models[1]
	if house.Model != "house" || house.OpenAI == nil || house.OpenAI.ID != "house" || house.ContextLength != 8192 {
		t.Fatalf("house entry = %+v (OpenAI %+v), want renamed copy of gemma4", house, house.OpenAI)
	}
	if resp.Models[2].OpenAI.ID != "gemma4" {
		t.Fatalf("renaming the alias changed the real model entry: %+v", resp.Models[2].OpenAI)
	}
}

func TestRouterListModelsWithBackendDown(t *testing.T) {
	f := newRouterFixture(t, map[string]config.AliasConfig{
		"house": {Backend: "a", Model: "gemma4"},
	})
	f.a.listErr = errors.New("connection refused")
	f.b.setModels("llama3")

	resp, err := f.router.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels() error = %v", err)
	}
	if len(resp.Models) != 1 || resp.Models[0].Name != "llama3" {
		t.Fatalf("ListModels() = %+v, want only llama3", resp.Models)
	}
}

func TestRouterShowModelUsesUpstreamName(t *testing.T) {
	f := newRouterFixture(t, map[string]config.AliasConfig{
		"house": {Backend: "b", Model: "qwen4"},
	})

	if _, err := f.router.ShowModel(context.Background(), "house"); err != nil {
		t.Fatalf("ShowModel() error = %v", err)
	}
	if f.b.shown != "qwen4" {
		t.Fatalf("backend asked to show %q, want qwen4", f.b.shown)
	}

	var notFound *ModelNotFoundError
	if _, err := f.router.ShowModel(context.Background(), "nope"); !errors.As(err, &notFound) {
		t.Fatalf("ShowModel(unknown) error = %v, want ModelNotFoundError", err)
	}
}

func TestNewRouterRejectsAliasToUnknownBackend(t *testing.T) {
	_, err := NewRouter([]NamedBackend{{Name: "a", Backend: &fakeBackend{}}}, map[string]config.AliasConfig{
		"house": {Backend: "b", Model: "m"},
	})
	if err == nil {
		t.Fatal("NewRouter() error = nil, want error")
	}
}

func TestNewRouterFromConfigKeepsOrder(t *testing.T) {
	cfg := &config.Config{
		Backends: map[string]*config.BackendConfig{
			"z": {Type: "openai", Endpoint: "http://z", Timeout: 1},
			"a": {Type: "ollama", Endpoint: "http://a", Timeout: 1},
		},
		BackendOrder: []string{"z", "a"},
	}
	r, err := NewRouterFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewRouterFromConfig() error = %v", err)
	}
	if len(r.backends) != 2 || r.backends[0].Name != "z" || r.backends[1].Name != "a" {
		t.Fatalf("backends = %+v, want z then a", r.backends)
	}
	if _, ok := r.backends[0].Backend.(*OpenAIBackend); !ok {
		t.Fatalf("z backend = %T, want *OpenAIBackend", r.backends[0].Backend)
	}
	if _, ok := r.backends[1].Backend.(*OllamaBackend); !ok {
		t.Fatalf("a backend = %T, want *OllamaBackend", r.backends[1].Backend)
	}
}

func newAllowListFixture(t *testing.T, aliases map[string]config.AliasConfig) routerFixture {
	t.Helper()
	f := newRouterFixture(t, aliases)
	// Backend "a" only allows gemma4; "b" allows everything.
	f.router.backends[0].Allowed = map[string]bool{"gemma4": true}
	f.router.byName["a"] = f.router.backends[0]
	return f
}

func TestRouterAllowedModelsLimitsListing(t *testing.T) {
	f := newAllowListFixture(t, nil)
	f.a.setModels("gemma4", "ministral-fp16", "llama3")
	f.b.setModels("qwen4")

	resp, err := f.router.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels() error = %v", err)
	}
	var names []string
	for _, m := range resp.Models {
		names = append(names, m.Name)
	}
	if want := []string{"gemma4", "qwen4"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("ListModels() names = %v, want %v", names, want)
	}
}

func TestRouterAllowedModelsRefusesOthersByName(t *testing.T) {
	f := newAllowListFixture(t, nil)
	f.a.setModels("gemma4", "ministral-fp16")

	if _, err := f.router.Resolve(context.Background(), "gemma4"); err != nil {
		t.Fatalf("Resolve(allowed) error = %v", err)
	}
	var notFound *ModelNotFoundError
	if _, err := f.router.Resolve(context.Background(), "ministral-fp16"); !errors.As(err, &notFound) {
		t.Fatalf("Resolve(not allowed) error = %v, want ModelNotFoundError", err)
	}
}

// A name one backend disallows can still be served by a later backend
// that allows it.
func TestRouterAllowedModelsFallsThroughToNextBackend(t *testing.T) {
	f := newAllowListFixture(t, nil)
	f.a.setModels("gemma4", "qwen4")
	f.b.setModels("qwen4")

	got, err := f.router.Resolve(context.Background(), "qwen4")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if got.BackendName != "b" {
		t.Fatalf("Resolve() backend = %q, want b (a doesn't allow qwen4)", got.BackendName)
	}
}

// Aliases are chosen in config, so they may point at models the backend's
// allow list leaves out, and still show in the model list.
func TestRouterAliasIgnoresAllowedModels(t *testing.T) {
	f := newAllowListFixture(t, map[string]config.AliasConfig{
		"tiny": {Backend: "a", Model: "ministral-fp16"},
	})
	f.a.setModels("gemma4", "ministral-fp16")

	got, err := f.router.Resolve(context.Background(), "tiny")
	if err != nil {
		t.Fatalf("Resolve(alias) error = %v", err)
	}
	if got.Model != "ministral-fp16" {
		t.Fatalf("Resolve(alias) = %+v", got)
	}

	resp, err := f.router.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels() error = %v", err)
	}
	var names []string
	for _, m := range resp.Models {
		names = append(names, m.Name)
	}
	if want := []string{"tiny", "gemma4"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("ListModels() names = %v, want %v", names, want)
	}
}

func TestNewRouterFromConfigAllowedModels(t *testing.T) {
	cfg := &config.Config{
		Backends: map[string]*config.BackendConfig{
			"o":   {Type: "ollama", Endpoint: "http://o", Timeout: 1, AllowedModels: []string{"gemma4"}},
			"all": {Type: "openai", Endpoint: "http://all", Timeout: 1},
		},
		BackendOrder: []string{"o", "all"},
	}
	r, err := NewRouterFromConfig(cfg)
	if err != nil {
		t.Fatalf("NewRouterFromConfig() error = %v", err)
	}
	if !reflect.DeepEqual(r.backends[0].Allowed, map[string]bool{"gemma4": true}) {
		t.Fatalf("o Allowed = %v", r.backends[0].Allowed)
	}
	if r.backends[1].Allowed != nil {
		t.Fatalf("all Allowed = %v, want nil (everything allowed)", r.backends[1].Allowed)
	}
}

func TestRouterInventory(t *testing.T) {
	f := newRouterFixture(t, map[string]config.AliasConfig{
		"house":   {Backend: "a", Model: "gemma4"},
		"offline": {Backend: "b", Model: "not-running"},
	})
	f.router.backends[1].Allowed = map[string]bool{"shared": true, "qwen4": true}
	f.router.byName["b"] = f.router.backends[1]
	f.a.setModels("gemma4", "shared")
	f.b.setModels("shared", "qwen4", "big-fp16")

	inv := f.router.Inventory(context.Background())

	if len(inv.Aliases) != 2 {
		t.Fatalf("Aliases = %+v", inv.Aliases)
	}
	if a := inv.Aliases[0]; a.Name != "house" || !a.Live || a.BackendName != "a" || a.Model != "gemma4" || a.Info.ContextLength != 8192 {
		t.Fatalf("house = %+v", a)
	}
	if a := inv.Aliases[1]; a.Name != "offline" || a.Live {
		t.Fatalf("offline = %+v, want not live", a)
	}

	type row struct {
		backend, name string
		allowed       bool
		shadowedBy    string
	}
	var got []row
	for _, m := range inv.Models {
		got = append(got, row{m.BackendName, m.Name, m.Allowed, m.ShadowedBy})
	}
	want := []row{
		{"a", "gemma4", true, ""},
		{"a", "shared", true, ""},
		{"b", "shared", true, "a"},
		{"b", "qwen4", true, ""},
		{"b", "big-fp16", false, ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Models =\n%+v\nwant\n%+v", got, want)
	}

	if len(inv.Backends) != 2 || !inv.Backends[0].Reachable || inv.Backends[1].ModelCount != 3 {
		t.Fatalf("Backends = %+v", inv.Backends)
	}
}

func TestRouterInventoryReportsUnreachableBackend(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.a.listErr = errors.New("connection refused")
	f.b.setModels("qwen4")

	inv := f.router.Inventory(context.Background())
	if a := inv.Backends[0]; a.Reachable || a.Error != "connection refused" || a.ModelCount != 0 {
		t.Fatalf("a status = %+v", a)
	}
	if b := inv.Backends[1]; !b.Reachable || b.Error != "" || b.ModelCount != 1 {
		t.Fatalf("b status = %+v", b)
	}
}
