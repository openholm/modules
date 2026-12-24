package seo

import (
	"log/slog"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// PublisherFunc contributes properties of the JSON-LD publisher (a schema.org Person or Organization) of a page.
// kind is "Person" or "Organization", by the setting seo.publisher. The result is merged into the publisher by
// NewHead: @id, name, url, sameAs and logo are the seo module's and are ignored, an empty value is left out, and a key
// another contributor registered earlier already set keeps that value. @type is ignored for a Person; for an
// Organization it may name a more specific schema.org type ("Dentist", "Restaurant"): a word of 3 to 61 letters that
// starts with a capital, else it is ignored.
type PublisherFunc func(p Page, kind string) map[string]any

type publisherContrib struct {
	module string
	f      PublisherFunc
}

// NodesFunc contributes nodes to the JSON-LD @graph of every page of a site (a business's locations). Each node should
// carry an @id under the site's address ("<SiteURL>#location-main") so others can point to it.
type NodesFunc func(p Page) []map[string]any

type nodesContrib struct {
	module string
	f      NodesFunc
}

var (
	contribMu  sync.RWMutex
	publishers []publisherContrib
	nodeFuncs  []nodesContrib
)

// AddPublisher registers f as the publisher contributor of module, called from the module's Register. Contributors
// run in the order they were added; adding a name again replaces its func in place. A contributor runs for a page
// only when Page.ModuleOn reports its module on (or is nil).
func AddPublisher(module string, f PublisherFunc) {
	contribMu.Lock()
	defer contribMu.Unlock()
	for i := range publishers {
		if publishers[i].module == module {
			publishers[i].f = f
			return
		}
	}
	publishers = append(publishers, publisherContrib{module, f})
}

// AddNodes registers f as the site-wide node contributor of module, called from the module's Register. Contributors
// run in the order they were added; adding a name again replaces its func in place. A contributor runs for a page only
// when Page.ModuleOn reports its module on (or is nil). Its nodes follow the page's own (Head.Nodes) in the graph.
func AddNodes(module string, f NodesFunc) {
	contribMu.Lock()
	defer contribMu.Unlock()
	for i := range nodeFuncs {
		if nodeFuncs[i].module == module {
			nodeFuncs[i].f = f
			return
		}
	}
	nodeFuncs = append(nodeFuncs, nodesContrib{module, f})
}

// siteNodes are the nodes of the node contributors on for p, in registration order; nil when there are none.
func siteNodes(p Page) []map[string]any {
	contribMu.RLock()
	list := slices.Clone(nodeFuncs)
	contribMu.RUnlock()
	var out []map[string]any
	for _, c := range list {
		if p.ModuleOn != nil && !p.ModuleOn(c.module) {
			continue
		}
		for _, n := range c.f(p) {
			if len(n) > 0 {
				out = append(out, n)
			}
		}
	}
	return out
}

// orgType is what a contributor may set as an organization's @type: a schema.org type name.
var orgType = regexp.MustCompile(`^[A-Z][A-Za-z]{2,60}$`)

// reserved are the publisher keys of the seo module: contributors cannot set them (@type: see PublisherFunc).
var reserved = map[string]bool{"@type": true, "@id": true, "name": true, "url": true, "sameAs": true, "logo": true}

// conflictLogged holds the module/key pairs already reported, so a conflict is logged once, not on every request.
var conflictLogged sync.Map

// contributions merges the publisher properties of the contributors on for p; nil when there are none.
func contributions(p Page, kind string) map[string]any {
	contribMu.RLock()
	list := slices.Clone(publishers)
	contribMu.RUnlock()
	out := map[string]any{}
	owner := map[string]string{}
	for _, c := range list {
		if p.ModuleOn != nil && !p.ModuleOn(c.module) {
			continue
		}
		got := c.f(p, kind)
		for _, k := range slices.Sorted(maps.Keys(got)) {
			v := got[k]
			if k == "@type" {
				if typ, _ := v.(string); kind != "Organization" || !orgType.MatchString(typ) {
					continue
				}
			} else if reserved[k] || isEmpty(v) {
				continue
			}
			if first, taken := owner[k]; taken {
				if _, seen := conflictLogged.LoadOrStore(c.module+"\x00"+k, true); !seen {
					slog.Warn("seo: publisher key set by two modules, the first one wins", "key", k, "kept", first, "ignored", c.module)
				}
				continue
			}
			out[k], owner[k] = v, c.module
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// isEmpty reports whether v is a value JSON-LD leaves out: nil, a blank string, an empty slice, array or map.
func isEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
		return rv.Len() == 0
	case reflect.Pointer, reflect.Interface:
		return rv.IsNil()
	}
	return false
}
