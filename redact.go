package main

import "regexp"

// macLike matches a Bluetooth address as Windows writes it in device paths ("_ff2d0012406b").
// It is masked in the diagnostic text, which users may paste into a public issue.
var macLike = regexp.MustCompile(`(?i)_[0-9a-f]{12}\b`)

func redact(s string) string { return macLike.ReplaceAllString(s, "_xxxxxxxxxxxx") }
