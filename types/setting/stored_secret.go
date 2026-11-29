package setting

// StoredSecret stands in for a secret that the core holds but never sends to
// a shell: an API key, a token, or one value of a stored map such as extra
// headers. Forms show it masked; submitting it unchanged keeps the stored
// value, so a shell can edit settings without receiving, or accidentally
// clearing, a secret.
const StoredSecret = "\u2063stored\u2063"

// StoredEntries returns a map in which each stored name holds StoredSecret.
func StoredEntries(names []string) map[string]string {
	if len(names) == 0 {
		return nil
	}
	out := make(map[string]string, len(names))
	for _, name := range names {
		out[name] = StoredSecret
	}
	return out
}
