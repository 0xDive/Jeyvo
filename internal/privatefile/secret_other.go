//go:build !windows

package privatefile

func protect(raw []byte) ([]byte, error)   { return raw, nil }
func unprotect(raw []byte) ([]byte, error) { return raw, nil }

func needsLegacyMigration() bool { return false }
