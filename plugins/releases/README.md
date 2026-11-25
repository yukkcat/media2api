Versioned protocol packages use the same schema as the remote update mechanism.
Run `go run ./cmd/media2api-plugin-packages` from the repository root to generate current baseline packages, bundled.json, and index.json.
The generator refuses to overwrite different bytes at an existing exact version. Publish new documentation under a new package version.
Historical releases remain in the remote index. bundled.json lists only the baseline initialized by the current build.
Data-only updates can reference the existing executor version; executable behavior changes require the corresponding executor deployment.
