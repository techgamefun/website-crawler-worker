package crawler

import (
	"regexp"
)

var emailPattern = regexp.MustCompile(`(?i)\b[A-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[A-Z0-9-]+(?:\.[A-Z0-9-]+)+\b`)
