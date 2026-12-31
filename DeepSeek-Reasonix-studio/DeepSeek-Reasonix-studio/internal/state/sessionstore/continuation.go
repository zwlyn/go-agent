package sessionstore

// ContinuationMeta identifies physical windows of a logical conversation.
type ContinuationMeta struct {
	RootID                    string `json:"root_id"`
	Sequence                  int    `json:"sequence"`
	RootTitle                 string `json:"root_title"`
	ParentDigest              string `json:"parent_digest"`
	ParentProviderFingerprint string `json:"parent_provider_fingerprint,omitempty"`
}
