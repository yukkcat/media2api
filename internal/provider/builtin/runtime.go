package builtin

import (
	"encoding/hex"
	"sort"

	"github.com/yukkcat/media2api/internal/pluginruntime"
)

// RuntimeEntries includes compiled templates and code from one immutable catalog.
func (catalog *Catalog) RuntimeEntries() ([]pluginruntime.Entry, error) {
	entries := []pluginruntime.Entry{}
	if catalog == nil {
		return entries, nil
	}
	for _, descriptor := range catalog.CodePluginDescriptors() {
		key := descriptor.Manifest.Key
		entries = append(entries, pluginruntime.Entry{Kind: "provider", ID: key.ID, Version: key.Version})
	}
	for _, revision := range catalog.entries {
		if revision.Template == nil {
			continue
		}
		checksum, err := revision.Template.Checksum()
		if err != nil {
			return nil, err
		}
		entries = append(entries, pluginruntime.Entry{Kind: "provider", Revision: revision.TemplateRevision, Checksum: hex.EncodeToString(checksum[:])})
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].ID+"\x00"+entries[i].Version+"\x00"+entries[i].Revision < entries[j].ID+"\x00"+entries[j].Version+"\x00"+entries[j].Revision
	})
	return entries, nil
}
