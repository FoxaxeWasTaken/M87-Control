package main

import "regexp"

// macLike : adresse Bluetooth du clavier telle que Windows l'écrit dans les chemins de périphériques
// (« _ff2d0012406b »). Masquée dans le diagnostic, qu'on peut être amené à publier dans une issue.
var macLike = regexp.MustCompile(`(?i)_[0-9a-f]{12}\b`)

func redact(s string) string { return macLike.ReplaceAllString(s, "_xxxxxxxxxxxx") }
