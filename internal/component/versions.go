// Package component owns the upstream component versions pinned by VPN.
package component

const (
	MoneroVersion = "0.18.5.5"
)

// SHA-256 of the upstream Linux amd64 archive for each pinned version, printed
// by go run ./cmd/pincheck after it checked upstream's signatures. Change a
// hash only together with its version. Nodes check these programs by this
// hash alone.
const (
	MoneroArchiveSHA256 = "143522112e46ff2a878e96986302da732fa51a34411e4a3a75e75c3775f82978"
)
