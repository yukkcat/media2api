package custom

import (
	"encoding/hex"
	"sort"

	"github.com/yukkcat/media2api/internal/pluginruntime"
)

// RuntimeEntries observes exactly the snapshot used for request resolution.
func (catalog *MemoryCatalog) RuntimeEntries() ([]pluginruntime.Entry, error) {
	entries := []pluginruntime.Entry{}
	if catalog == nil {
		return entries, nil
	}
	snapshot := catalog.current.Load()
	if snapshot == nil {
		return entries, nil
	}
	for revision, entry := range snapshot.entries {
		checksum, err := entry.template.Checksum()
		if err != nil {
			return nil, err
		}
		active := entry.active
		entries = append(entries, pluginruntime.Entry{Kind: "client", Revision: revision, Checksum: hex.EncodeToString(checksum[:]), AcceptsNew: &active})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Revision < entries[j].Revision })
	return entries, nil
}
