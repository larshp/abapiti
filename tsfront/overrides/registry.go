// Package overrides holds source-pinned package adaptations. Generic lowering
// knows only this registry; package-specific mappings belong in this directory.
package overrides

import (
	"crypto/sha256"
	"fmt"
	"sort"

	"github.com/oisee/abapiti/hir"
)

type Key struct{ File, Symbol, Kind string }

// Patterns groups reviewed adaptations under one enclosing source fingerprint.
// Annotation changes are never inferred from a library type name globally.
type Patterns struct {
	Expressions map[string]func() *hir.Expr
	Statements  map[string]func() *hir.Stmt
	Annotations map[string]hir.Type
	// DenseCallbacks certifies these exact calls: dense receiver and callback
	// does not change its membership. No general sparse-array ABI is claimed.
	DenseCallbacks map[string]bool
	// MatchTests certifies that these match results are only consumed as a null test or truth value.
	MatchTests map[string]bool
	// StaticInitializers names reviewed allocations whose eager/lazy timing is unobservable.
	StaticInitializers map[string]bool
	// CheckedCasts certifies these exact `x as Sub` assertions as nominal
	// downcasts the source has already proven (an enclosing instanceof of the
	// same pure expression); they lower to ABAP's checked ?=.
	CheckedCasts map[string]bool
	// Sentinels names module constants that are frozen shared empty
	// containers used for copy-on-write: `X as T` allocates a fresh empty T and
	// `c === X` is false, as if every instance had owned its container from the
	// start. Certified only where nothing outside the setters writes the
	// container and identity with X is never observed elsewhere.
	Sentinels map[string]bool
	// SourceGuard pins a dependency used in an adapter safety proof.
	SourceGuard bool
}
type Entry struct {
	// FullSource retires a legacy workload adapter when general lowering is
	// available. Full closures still validate its pin but lower original source.
	FullSource bool
	// GeneratorSnapshot marks a workload-only eager generator ABI. Full-closure
	// lowering validates the fingerprint but uses the resumable source body.
	GeneratorSnapshot bool
	ID                string
	Key               Key
	SHA256            string
	Rationale         string
	// References name declarations introduced by a replacement rather than its source.
	References []Key
	// Exactly one builder is provided. Builders must return fresh nodes.
	Result      func() hir.Type
	Types       map[string]hir.Type
	Interface   func() *hir.Interface
	Statements  map[string]func() *hir.Stmt
	Expression  func() *hir.Expr
	Body        func() *hir.Stmt
	Method      func() *hir.Method
	Expressions map[string]func() *hir.Expr
	Patterns    *Patterns
	// UnprunedPatterns replaces Patterns when no reachability manifest is used.
	// This keeps frozen workload artifacts stable while extending full closures.
	UnprunedPatterns *Patterns
	// UnprunedMethod replaces a workload-only method under the same source pin.
	UnprunedMethod func() *hir.Method
	// Assume names a property the lowering may take for granted at the
	// target ("pure-static-initializer"); the source is still lowered.
	Assume string
}
type Registry struct{ entries map[Key]Entry }

func Fingerprint(span string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(span))) }
func New(entries ...Entry) (*Registry, error) {
	r := &Registry{entries: map[Key]Entry{}}
	ids := map[string]bool{}
	for _, e := range entries {
		if e.ID == "" || e.Key.File == "" || e.Key.Symbol == "" || e.Key.Kind == "" || e.Rationale == "" || len(e.SHA256) != 64 || builderCount(e) != 1 {
			return nil, fmt.Errorf("invalid override %q", e.ID)
		}
		if _, exists := r.entries[e.Key]; exists || ids[e.ID] {
			return nil, fmt.Errorf("duplicate override %s", e.ID)
		}
		ids[e.ID] = true
		r.entries[e.Key] = e
	}
	return r, nil
}
func (r *Registry) Lookup(key Key, span, location string) (Entry, bool, error) {
	if r == nil {
		return Entry{}, false, nil
	}
	e, ok := r.entries[key]
	if !ok {
		return Entry{}, false, nil
	}
	if got := Fingerprint(span); got != e.SHA256 {
		return Entry{}, true, fmt.Errorf("override %s is stale: source changed at %s (got %s, want %s)", e.ID, location, got, e.SHA256)
	}
	return e, true, nil
}

// WithReachability selects variants without modifying the validated registry.
func (r *Registry) WithReachability(pruned bool) *Registry {
	if r == nil || pruned {
		return r
	}
	selected := &Registry{entries: map[Key]Entry{}}
	for key, e := range r.entries {
		if e.FullSource {
			selected.entries[key] = Entry{ID: e.ID, Key: e.Key, SHA256: e.SHA256, Rationale: e.Rationale, Assume: "source"}
			continue
		}
		if e.UnprunedPatterns != nil {
			e.Patterns = e.UnprunedPatterns
		}
		if e.UnprunedMethod != nil {
			e.Method = e.UnprunedMethod
		}
		selected.entries[key] = e
	}
	return selected
}

func (r *Registry) Inventory() []Entry {
	var out []Entry
	if r != nil {
		for _, e := range r.entries {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func builderCount(e Entry) int {
	n := 0
	if e.Patterns != nil && (len(e.Patterns.Expressions) > 0 || len(e.Patterns.Statements) > 0 || len(e.Patterns.Annotations) > 0 || len(e.Patterns.DenseCallbacks) > 0 || len(e.Patterns.CheckedCasts) > 0 || len(e.Patterns.MatchTests) > 0 || len(e.Patterns.StaticInitializers) > 0 || len(e.Patterns.Sentinels) > 0 || e.Patterns.SourceGuard) {
		n++
	}
	if e.Result != nil {
		n++
	}
	if len(e.Types) > 0 {
		n++
	}
	if e.Interface != nil {
		n++
	}
	if len(e.Statements) > 0 {
		n++
	}
	if e.Expression != nil {
		n++
	}
	if e.Body != nil {
		n++
	}
	if e.Method != nil {
		n++
	}
	if len(e.Expressions) > 0 {
		n++
	}
	if e.Assume != "" {
		n++
	}
	return n
}
