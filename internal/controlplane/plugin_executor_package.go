package controlplane

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

var ErrPluginExecutorUnavailable = errors.New("the exact plugin executor required by this package is unavailable")

// ExecutorReference names audited code already installed with the host. A
// release never supplies executable code or changes this executor's behavior.
type ExecutorReference struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

type executorDefinition struct {
	Revision string            `json:"revision,omitempty"`
	Executor ExecutorReference `json:"executor"`
}

func codeExecutorDefinitions(input ProtocolPluginInput) (ExecutorReference, ExecutorReference, bool, error) {
	read := func(raw json.RawMessage) (ExecutorReference, bool, error) {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return ExecutorReference{}, false, fmt.Errorf("%w: invalid protocol definition", ErrInvalidArgument)
		}
		if _, exists := fields["executor"]; !exists {
			return ExecutorReference{}, false, nil
		}
		check := json.NewDecoder(bytes.NewReader(raw))
		if err := uniqueReleaseJSON(check, 0); err != nil {
			return ExecutorReference{}, true, fmt.Errorf("%w: invalid executor JSON: %w", ErrInvalidArgument, err)
		}
		if _, err := check.Token(); err != io.EOF {
			return ExecutorReference{}, true, fmt.Errorf("%w: invalid executor JSON", ErrInvalidArgument)
		}
		var definition executorDefinition
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&definition); err != nil {
			return ExecutorReference{}, true, fmt.Errorf("%w: executor references cannot contain mapping fields", ErrInvalidArgument)
		}
		if err := (publicplugin.PluginKey{Kind: publicplugin.PluginKindClient, ID: definition.Executor.ID, Version: definition.Executor.Version}).Validate(); err != nil {
			return ExecutorReference{}, true, fmt.Errorf("%w: invalid exact executor reference", ErrInvalidArgument)
		}
		return definition.Executor, true, nil
	}
	client, clientCode, err := read(input.ClientDefinition)
	if err != nil {
		return client, ExecutorReference{}, false, err
	}
	provider, providerCode, err := read(input.ProviderDefinition)
	if err != nil {
		return client, provider, false, err
	}
	if clientCode != providerCode {
		return client, provider, false, fmt.Errorf("%w: both directions must reference installed executors or declare JSON mappings", ErrInvalidArgument)
	}
	return client, provider, clientCode, nil
}

func validateCodeProtocolPlugin(input ProtocolPluginInput, client, provider ExecutorReference) (ProtocolPluginValidation, error) {
	digest := sha256.Sum256([]byte(input.ID + "\x00" + input.Version))
	revision := "plugin-" + hex.EncodeToString(digest[:])
	clientJSON, _ := json.Marshal(executorDefinition{Revision: revision, Executor: client})
	providerJSON, _ := json.Marshal(executorDefinition{Revision: revision, Executor: provider})
	clientChecksum := sha256.Sum256(clientJSON)
	providerChecksum := sha256.Sum256(providerJSON)
	input.ClientDefinition, input.ProviderDefinition = clientJSON, providerJSON
	return ProtocolPluginValidation{
		Input: input, RuntimeRevision: revision, CodeBacked: true,
		Client:   ClientProtocolTemplateValidation{Revision: revision, Definition: clientJSON, Checksum: clientChecksum[:]},
		Provider: ProtocolTemplateValidation{Revision: revision, Definition: providerJSON, Checksum: providerChecksum[:]},
	}, nil
}

func protocolPluginInputFromRecord(item ProtocolPlugin) ProtocolPluginInput {
	return ProtocolPluginInput{
		ID: item.ID, Name: item.Name, Author: item.Author, Version: item.Version, Description: item.Description,
		Documentation: item.Documentation, ClientDocumentation: item.ClientDocumentation, ProviderDocumentation: item.ProviderDocumentation,
		ClientDefinition: item.ClientDefinition, ProviderDefinition: item.ProviderDefinition,
	}
}

func resolveCodePackage(input ProtocolPluginInput, installed *PluginCatalog) (PluginDescriptor, PluginDescriptor, error) {
	clientRef, providerRef, codeBacked, err := codeExecutorDefinitions(input)
	if err != nil {
		return PluginDescriptor{}, PluginDescriptor{}, err
	}
	if !codeBacked {
		return PluginDescriptor{}, PluginDescriptor{}, fmt.Errorf("%w: package does not reference compiled executors", ErrInvalidArgument)
	}
	if installed == nil {
		return PluginDescriptor{}, PluginDescriptor{}, ErrPluginExecutorUnavailable
	}
	find := func(kind publicplugin.PluginKind, ref ExecutorReference) (PluginDescriptor, bool) {
		for _, descriptor := range installed.descriptors {
			if descriptor.Manifest.Key == (publicplugin.PluginKey{Kind: kind, ID: ref.ID, Version: ref.Version}) &&
				descriptor.Manifest.Lifecycle == publicplugin.LifecyclePublished && descriptor.PackageID == "" {
				return descriptor, true
			}
		}
		return PluginDescriptor{}, false
	}
	client, clientFound := find(publicplugin.PluginKindClient, clientRef)
	provider, providerFound := find(publicplugin.PluginKindProvider, providerRef)
	if !clientFound || !providerFound {
		return PluginDescriptor{}, PluginDescriptor{}, ErrPluginExecutorUnavailable
	}
	family := client.Manifest.ProtocolFamily
	other := provider.Manifest.ProtocolFamily
	if family == nil || other == nil || *family != *other || client.Origin != provider.Origin {
		return PluginDescriptor{}, PluginDescriptor{}, fmt.Errorf("%w: executor references must belong to one protocol family", ErrInvalidArgument)
	}
	if family.ID != "media2api/"+input.ID || family.Name != input.Name || family.Author != input.Author {
		return PluginDescriptor{}, PluginDescriptor{}, fmt.Errorf("%w: package identity must match the installed protocol family", ErrInvalidArgument)
	}
	for _, descriptor := range []PluginDescriptor{client, provider} {
		if descriptor.baselinePackageVersion() == input.Version {
			doc, _ := json.Marshal(descriptor.Manifest.Documentation)
			selected := packageDocumentation(ProtocolPlugin{Documentation: input.Documentation, ClientDocumentation: input.ClientDocumentation, ProviderDocumentation: input.ProviderDocumentation}, descriptor.Manifest.Key.Kind)
			next, _ := json.Marshal(selected)
			if !bytes.Equal(doc, next) {
				return PluginDescriptor{}, PluginDescriptor{}, fmt.Errorf("%w: publish changed package contents under a new version", ErrInvalidArgument)
			}
		}
	}
	return client, provider, nil
}

// ValidateProtocolPluginExecutors checks references against this host's audited
// code catalog. Declarative mappings are validated separately by the compiler.
func ValidateProtocolPluginExecutors(input ProtocolPluginInput, installed *PluginCatalog) error {
	_, _, codeBacked, err := codeExecutorDefinitions(input)
	if err != nil || !codeBacked {
		return err
	}
	_, _, err = resolveCodePackage(input, installed)
	return err
}

// ValidateCodePackageBinding validates the exact installed executor, rather than
// treating a display protocol name as evidence that a package is executable.
func ValidateCodePackageBinding(input ProtocolPluginInput, installed *PluginCatalog, protocol, adapter string) error {
	_, provider, err := resolveCodePackage(input, installed)
	if err != nil {
		return err
	}
	if provider.ProviderBinding == nil || provider.ProviderBinding.Protocol != protocol || provider.ProviderBinding.AdapterRevision != adapter {
		return fmt.Errorf("%w: channel binding differs from the package executor", ErrInvalidArgument)
	}
	return nil
}

func packageDocumentation(item ProtocolPlugin, kind publicplugin.PluginKind) *publicplugin.Documentation {
	doc := item.ClientDocumentation
	if kind == publicplugin.PluginKindProvider {
		doc = item.ProviderDocumentation
	}
	if doc == nil {
		return item.Documentation
	}
	if item.Documentation == nil {
		return doc
	}
	// Common introduction fields precede purpose-specific documentation. A
	// purpose-specific field with the same name replaces the common field.
	merged := *doc
	if merged.GuideMarkdown == "" {
		merged.GuideMarkdown = item.Documentation.GuideMarkdown
	}
	merged.Overview = append([]publicplugin.DocField{}, item.Documentation.Overview...)
	for _, field := range doc.Overview {
		found := false
		for index := range merged.Overview {
			if merged.Overview[index].Name == field.Name {
				merged.Overview[index] = field
				found = true
				break
			}
		}
		if !found {
			merged.Overview = append(merged.Overview, field)
		}
	}
	merged.Links = append([]publicplugin.DocLink{}, item.Documentation.Links...)
	for _, link := range doc.Links {
		found := false
		for _, old := range merged.Links {
			if old == link {
				found = true
				break
			}
		}
		if !found {
			merged.Links = append(merged.Links, link)
		}
	}
	return &merged
}

func projectCodePackage(item ProtocolPlugin, installed *PluginCatalog) ([]PluginDescriptor, error) {
	client, provider, err := resolveCodePackage(protocolPluginInputFromRecord(item), installed)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPluginCatalogUnavailable, err)
	}
	result := make([]PluginDescriptor, 0, 2)
	for _, source := range []PluginDescriptor{client, provider} {
		descriptor := clonePluginDescriptor(source)
		key := descriptor.Manifest.Key
		descriptor.BaselinePackageVersion = ""
		descriptor.ExecutionKey, descriptor.PackageID = &key, item.ID
		descriptor.Manifest.Key.Version = item.Version
		descriptor.Manifest.Description = item.Description
		descriptor.Manifest.Lifecycle = publicplugin.Lifecycle(strings.ToLower(item.Status))
		descriptor.Manifest.Documentation = packageDocumentation(item, key.Kind)
		result = append(result, descriptor)
	}
	return result, nil
}
