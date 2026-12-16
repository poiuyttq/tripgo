package problemtype

import "strings"

const baseURI = "https://tripgo.example/problems/"

func URI(code string) string {
	return baseURI + strings.ReplaceAll(code, "_", "-")
}
