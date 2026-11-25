// Package objectstore routes Artifact objects to local or configured S3 stores.
package objectstore

import objectstores3 "github.com/yukkcat/media2api/internal/platform/objectstore/s3"

// Config contains the local store and independently named cloud destinations.
type Config struct {
	LocalRoot           string
	LocalPublicEndpoint string
	LocalSigningKey     []byte
	Profiles            map[string]objectstores3.Config
}
