package model

// Blacklist is whether one path is protected, as GetBlacklist reports it:
// every mutation refuses a blacklisted path.
//
// Parameters:
//   - Reason: the pattern the path matches, "" when it is not blacklisted.
type Blacklist struct {
	Path        string `json:"path"`
	Blacklisted bool   `json:"blacklisted"`
	Reason      string `json:"reason,omitempty"`
}

// BlacklistPatterns are the patterns of the protected paths, as
// ListBlacklist reports them.
//
// Parameters:
//   - Patterns: the regular expressions as written, the one protecting the
//     miner's own data folder last.
//   - File: the blacklist file of the project, one pattern per line.
//   - Seeded: File exists (index writes it with the defaults); without it the
//     patterns are the built-in defaults.
type BlacklistPatterns struct {
	Patterns []string `json:"patterns"`
	File     string   `json:"file"`
	Seeded   bool     `json:"seeded"`
}
