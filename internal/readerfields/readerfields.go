// Package readerfields checks a served document against the JSON fields the
// types of an older release had. Only tests use it.
//
// A CLI decodes every answer with unknown fields refused, so one field an
// older CLI does not know turns its read into "the KubeMemLens aggregated API
// returned an unexpected response". v1.0.6.json lists, for each type that
// release could be served, the fields the type had at the v1.0.6 tag. It was
// written by List in a checkout of that tag and is not edited by hand.
package readerfields

import (
	_ "embed"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
)

//go:embed v1.0.6.json
var v106 []byte

// V106Schema is the snapshot schema the v1.0.6 CLI asks for.
const V106Schema = "8"

// V106 returns the fields of each type at the v1.0.6 tag, keyed by TypeName.
func V106() map[string][]string {
	known := map[string][]string{}
	if err := json.Unmarshal(v106, &known); err != nil {
		panic(err)
	}
	return known
}

// TypeName is the key of a type in a field list.
func TypeName(t reflect.Type) string {
	parts := strings.Split(t.PkgPath(), "/")
	return parts[len(parts)-1] + "." + t.Name()
}

func element(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	return t
}

// opaque is true for a type whose fields are not this project's to list.
func opaque(t reflect.Type) bool {
	return t.Kind() != reflect.Struct || t.PkgPath() == "time" || strings.Contains(t.PkgPath(), "k8s.io")
}

// fields returns a struct's JSON fields and their types, with the fields of
// an embedded struct that has no name of its own folded in.
func fields(t reflect.Type, into map[string]reflect.Type) {
	for index := 0; index < t.NumField(); index++ {
		field := t.Field(index)
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name == "-" || !field.IsExported() {
			continue
		}
		if name == "" && field.Anonymous {
			inner := field.Type
			for inner.Kind() == reflect.Pointer {
				inner = inner.Elem()
			}
			fields(inner, into)
			continue
		}
		if name == "" {
			name = field.Name
		}
		into[name] = field.Type
	}
}

// List returns the fields of every type reachable from the documents.
func List(documents ...any) map[string][]string {
	list := map[string][]string{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		t = element(t)
		if _, done := list[TypeName(t)]; done || opaque(t) {
			return
		}
		has := map[string]reflect.Type{}
		fields(t, has)
		names := make([]string, 0, len(has))
		for name := range has {
			names = append(names, name)
		}
		sort.Strings(names)
		list[TypeName(t)] = names
		for _, name := range names {
			walk(has[name])
		}
	}
	for _, document := range documents {
		walk(reflect.TypeOf(document))
	}
	return list
}

// Unknown walks a decoded JSON value beside the Go type it was written from.
// It adds to paths the path of every field the older type did not have, and
// to names the same fields as type.field. Nothing under such a field is read.
func Unknown(value any, document any, known map[string][]string, paths, names map[string]struct{}) {
	unknown(value, reflect.TypeOf(document), element(reflect.TypeOf(document)).Name(), known, paths, names)
}

func unknown(value any, t reflect.Type, path string, known map[string][]string, paths, names map[string]struct{}) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		items, _ := value.([]any)
		for _, item := range items {
			unknown(item, t.Elem(), path, known, paths, names)
		}
	case reflect.Map:
		entries, _ := value.(map[string]any)
		for _, entry := range entries {
			unknown(entry, t.Elem(), path, known, paths, names)
		}
	case reflect.Struct:
		object, isObject := value.(map[string]any)
		if opaque(t) || !isObject {
			return
		}
		has := map[string]reflect.Type{}
		fields(t, has)
		had := map[string]struct{}{}
		for _, name := range known[TypeName(t)] {
			had[name] = struct{}{}
		}
		for name, inner := range object {
			fieldType, current := has[name]
			if _, older := had[name]; !older || !current {
				paths[path+"."+name] = struct{}{}
				names[TypeName(t)+"."+name] = struct{}{}
				continue
			}
			unknown(inner, fieldType, path+"."+name, known, paths, names)
		}
	}
}

// Added lists, as type.field, every field reachable from the documents that
// the older type did not have.
func Added(known map[string][]string, documents ...any) map[string]struct{} {
	added := map[string]struct{}{}
	seen := map[reflect.Type]struct{}{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		t = element(t)
		if _, done := seen[t]; done || opaque(t) {
			return
		}
		seen[t] = struct{}{}
		has := map[string]reflect.Type{}
		fields(t, has)
		had := map[string]struct{}{}
		for _, name := range known[TypeName(t)] {
			had[name] = struct{}{}
		}
		for name, fieldType := range has {
			if _, older := had[name]; !older {
				added[TypeName(t)+"."+name] = struct{}{}
				continue
			}
			walk(fieldType)
		}
	}
	for _, document := range documents {
		walk(reflect.TypeOf(document))
	}
	return added
}

// Sorted returns a set's members in order.
func Sorted(set map[string]struct{}) []string {
	members := make([]string, 0, len(set))
	for member := range set {
		members = append(members, member)
	}
	sort.Strings(members)
	return members
}
