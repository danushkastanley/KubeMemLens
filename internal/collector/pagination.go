package collector

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/danushkastanley/kube-memlens/internal/api"
)

const (
	defaultContainerPageSize = 500
	maxContainerPageSize     = 500
	// "v3.", scope digest, ".", generation digest, ".", key digest.
	scopedContinueTokenBytes = 3 + 16 + 1 + 16 + 1 + 64
	// The format before: "v2.", combined scope digest, ".", key digest.
	earlierContinueTokenBytes = 3 + 16 + 1 + 64
	generationSeparator       = "\x1f"
)

// ErrContinueExpired means the token was valid when it was issued but cannot
// be continued: the collector has restarted, or the token is in the format an
// earlier version issued. The client should start the list again.
var ErrContinueExpired = errors.New("continue token has expired; start the list again")

var errContinueInvalid = errors.New("continue token is invalid")

// GenerationScope binds a continuation scope to one collector generation. The
// two are kept apart in the token so that a token from an earlier generation
// can be told from one replayed against a different view.
func GenerationScope(scope, generation string) string {
	return scope + generationSeparator + generation
}

// keyedContainer is one record of a direct container page. At schema 9 a
// not-running container is a record too: notRunning is set and item is zero,
// so both lists share one ordering, one limit and one cursor (ADR 0037).
type keyedContainer struct {
	key        string
	item       api.ContainerSnapshot
	notRunning *api.NotRunningContainer
}

type PageSelection struct {
	Indexes  []int
	Continue string
}

func writeContainerPage(w http.ResponseWriter, r *http.Request, store *Store, opts HandlerOptions) {
	schema, err := readSnapshotSchema(w, r)
	if err != nil {
		return
	}
	limit, err := pageLimit(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tokenScope := GenerationScope("direct:containers", store.Generation())
	after, err := decodeScopedContainerCursor(r.URL.Query().Get("continue"), tokenScope)
	if errors.Is(err, ErrContinueExpired) {
		writeError(w, http.StatusGone, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	now := time.Now().UTC()
	containers := store.ListContainers(now, opts.SnapshotTTL)
	items := make([]keyedContainer, len(containers))
	for index, item := range containers {
		items[index] = keyedContainer{key: containerSortKey(item), item: item}
	}
	if schema >= api.NotRunningSnapshotSchemaVersion {
		items = append(items, keyNotRunning(store.ListNotRunningScoped(ReadScope{}, now, opts.SnapshotTTL))...)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	start := sort.Search(len(items), func(index int) bool {
		return items[index].key > after
	})
	end := min(start+limit, len(items))
	for {
		page := pageContainerItems(items[start:end])
		if end < len(items) && end > start {
			page.Continue = encodeScopedContainerCursor(tokenScope, items[end-1].key)
		}
		body, encodeErr := encodeBoundedJSON(api.SnapshotView(page, schema), opts.MaxResponseBytes)
		if encodeErr == nil {
			writeJSONBody(w, http.StatusOK, body)
			return
		}
		if end-start <= 1 {
			writeError(w, http.StatusInsufficientStorage, "one container exceeds the configured maximum response size")
			return
		}
		end = start + (end-start)/2
	}
}

func pageLimit(query url.Values) (int, error) {
	value := query.Get("limit")
	if value == "" {
		return defaultContainerPageSize, nil
	}
	limit, err := strconv.Atoi(value)
	if err != nil || limit < 1 || limit > maxContainerPageSize {
		return 0, fmt.Errorf("limit must be between 1 and %d", maxContainerPageSize)
	}
	return limit, nil
}

func containerSortKey(item api.ContainerSnapshot) string {
	identity := strings.Join([]string{item.Namespace, item.PodName, item.ContainerName, item.ContainerID, item.NodeName}, "\x00")
	digest := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(digest[:])
}

// pageContainerItems splits the page's records into its containers and, at
// schema 9, its not-running containers, each in key order.
func pageContainerItems(items []keyedContainer) api.ContainerPage {
	page := api.ContainerPage{Items: make([]api.ContainerSnapshot, 0, len(items))}
	for index := range items {
		if items[index].notRunning != nil {
			page.NotRunning = append(page.NotRunning, *items[index].notRunning)
			continue
		}
		page.Items = append(page.Items, items[index].item)
	}
	return page
}

// PaginateContainers returns one deterministic page and binds its continuation
// token to the already-authorised resource scope. A token from a namespace or
// cluster view cannot be replayed against another view.
func PaginateContainers(items []api.ContainerSnapshot, query url.Values, scope string) (api.ContainerPage, error) {
	keys := make([]string, len(items))
	for index, item := range items {
		keys[index] = strings.Join([]string{item.Namespace, item.PodUID, item.PodName, item.ContainerName, item.ContainerID, item.NodeName}, "\x00")
	}
	selection, err := PaginateKeys(keys, query, scope)
	if err != nil {
		return api.ContainerPage{}, err
	}
	page := api.ContainerPage{Items: make([]api.ContainerSnapshot, len(selection.Indexes)), Continue: selection.Continue}
	for offset, index := range selection.Indexes {
		page.Items[offset] = items[index]
	}
	return page, nil
}

// PaginateKeys selects at most 500 stable item identities. The returned indexes
// are ordered by an opaque digest, so continuation tokens reveal neither names
// nor namespaces and remain bound to the caller's authorised resource scope.
func PaginateKeys(keys []string, query url.Values, scope string) (PageSelection, error) {
	limit, err := pageLimit(query)
	if err != nil {
		return PageSelection{}, err
	}
	after, err := decodeScopedContainerCursor(query.Get("continue"), scope)
	if err != nil {
		return PageSelection{}, err
	}
	type keyedIndex struct {
		key   string
		index int
	}
	keyed := make([]keyedIndex, len(keys))
	for index, identity := range keys {
		digest := sha256.Sum256([]byte(identity))
		keyed[index] = keyedIndex{key: hex.EncodeToString(digest[:]), index: index}
	}
	sort.Slice(keyed, func(i, j int) bool { return keyed[i].key < keyed[j].key })
	start := sort.Search(len(keyed), func(index int) bool { return keyed[index].key > after })
	end := min(start+limit, len(keyed))
	selection := PageSelection{Indexes: make([]int, end-start)}
	for offset, item := range keyed[start:end] {
		selection.Indexes[offset] = item.index
	}
	if end < len(keyed) && end > start {
		selection.Continue = encodeScopedContainerCursor(scope, keyed[end-1].key)
	}
	return selection, nil
}

func scopeDigests(scope string) (view, generation string) {
	name, generationName, _ := strings.Cut(scope, generationSeparator)
	viewSum, generationSum := sha256.Sum256([]byte(name)), sha256.Sum256([]byte(generationName))
	return hex.EncodeToString(viewSum[:8]), hex.EncodeToString(generationSum[:8])
}

func encodeScopedContainerCursor(scope, key string) string {
	view, generation := scopeDigests(scope)
	return "v3." + view + "." + generation + "." + key
}

func decodeScopedContainerCursor(token, scope string) (string, error) {
	if token == "" {
		return "", nil
	}
	if len(token) == earlierContinueTokenBytes && strings.HasPrefix(token, "v2.") {
		return "", ErrContinueExpired
	}
	parts := strings.Split(token, ".")
	if len(token) != scopedContinueTokenBytes || len(parts) != 4 || parts[0] != "v3" {
		return "", errContinueInvalid
	}
	if _, err := hex.DecodeString(parts[3]); err != nil || len(parts[3]) != sha256.Size*2 {
		return "", errContinueInvalid
	}
	view, generation := scopeDigests(scope)
	if parts[1] != view {
		return "", errContinueInvalid
	}
	if parts[2] != generation {
		return "", ErrContinueExpired
	}
	return parts[3], nil
}

// keyNotRunning keys each not-running container as writeContainerPage keys a
// container, so both share one ordering and one cursor.
func keyNotRunning(entries []api.NotRunningContainer) []keyedContainer {
	items := make([]keyedContainer, len(entries))
	for index := range entries {
		entry := entries[index]
		identity := strings.Join([]string{entry.Namespace, entry.PodName, entry.ContainerName, entry.ContainerID, entry.NodeName}, "\x00")
		digest := sha256.Sum256([]byte(identity))
		items[index] = keyedContainer{key: hex.EncodeToString(digest[:]), notRunning: &entry}
	}
	return items
}
