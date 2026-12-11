package api

// ValidToken checks the bounded Bearer wire grammar shared by provisioning and
// verification: 1–72 ASCII letters, digits, or -._~+/, optionally followed by
// = padding. It allocates no memory and rejects whitespace/control characters.
func ValidToken(token string) bool {
	if len(token) < 1 || len(token) > 72 {
		return false
	}

	padding := false
	for i, c := range []byte(token) {
		if c == '=' {
			if i == 0 {
				return false
			}
			padding = true
			continue
		}
		if padding {
			return false
		}
		if c >= 'a' && c <= 'z' ||
			c >= 'A' && c <= 'Z' ||
			c >= '0' && c <= '9' ||
			c == '-' ||
			c == '.' ||
			c == '_' ||
			c == '~' ||
			c == '+' ||
			c == '/' {
			continue
		}
		return false
	}
	return true
}
