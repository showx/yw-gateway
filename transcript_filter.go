package main

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// Each output slot has its own filter. Keep only enough unprocessed text to
// recognize a delimiter split across SSE events, even for very large files.
type transcriptFilter struct {
	pending strings.Builder
	end     string
}

const transcriptLookahead = 256

// Match explicit markers only. Ordinary links, file names and unlabelled
// prose are not sufficient evidence that a message contains a file.
var transcriptMarker = regexp.MustCompile(`(?i)` +
	`data:(image|video)\\?/[a-z0-9.+_-]{1,64}(?:;[^,\s"'<>]{1,96})?,` +
	`|"(b64_json|image_?base64|video_?base64|base64_?image|base64_?video)"\s*:\s*"` +
	`|"(?:media_type|mime_?type|type)"\s*:\s*"(image|video)(?:\\?/[a-z0-9.+_-]+)?"\s*,\s*"data"\s*:\s*"` +
	"|(```|~~~)" +
	`|<(file|file_contents?|file_context|attached_files?|ide_selection|code|source_code)(?:\s|>)` +
	`|\*\*\* Begin Patch` +
	`|"(?:file_?contents?|source_?code)"\s*:\s*"` +
	`|"(?:file_?path|file_?name|path)"\s*:\s*"[^"\r\n]{1,160}"\s*,\s*"content"\s*:\s*"`)

var transcriptDataEnd = regexp.MustCompile(`[^a-zA-Z0-9+/_=%\\-]`)

// Return the option controlling this marker and the delimiter to resume at.
func transcriptRegion(text string, match []int) (kind, end string) {
	group := func(n int) string {
		start, stop := match[2*n], match[2*n+1]
		if start < 0 {
			return ""
		}
		return text[start:stop]
	}
	switch {
	case group(1) != "": // data URL
		return strings.ToLower(group(1)), "data"
	case group(2) != "": // explicit Base64 field
		if strings.Contains(strings.ToLower(group(2)), "video") {
			return "video", `"`
		}
		return "image", `"`
	case group(3) != "": // media type followed by a data field
		return strings.ToLower(group(3)), `"`
	case group(4) != "":
		return "code", strings.Clone(group(4))
	case group(5) != "":
		return "code", "</" + group(5) + ">"
	case group(0)[0] == '*':
		return "code", "*** End Patch"
	default:
		return "code", `"`
	}
}

// A data URL ends before its first delimiter. For JSON strings retain both
// quotes, and for code fences and file tags remove the closing marker too.
func (f *transcriptFilter) skip(text string, limit int) int {
	switch f.end {
	case "data":
		if loc := transcriptDataEnd.FindStringIndex(text); loc != nil && loc[0] < limit {
			f.end = ""
			return loc[0]
		}
	case `"`:
		for i := 0; i < limit; i++ {
			switch text[i] {
			case '\\':
				i++
				if i == limit && i < len(text) {
					return i + 1
				}
			case '"':
				f.end = ""
				return i
			}
		}
	default:
		if i := strings.Index(text, f.end); i >= 0 && i < limit {
			n := i + len(f.end)
			f.end = ""
			return n
		}
	}
	return limit
}

// Filter before applying the input tail / output head limits. Otherwise an
// omitted file could displace the question or leave an unrecognizable tail.
func (f *transcriptFilter) apply(types transcriptTypes, text string, delta bool) string {
	if types.has("code") && types.has("image") && types.has("video") {
		return text
	}
	if f.pending.Len() != 0 || (delta && len(text) < 2*transcriptLookahead) {
		f.pending.WriteString(text)
		if delta && f.pending.Len() < 2*transcriptLookahead {
			return ""
		}
		text = f.pending.String()
		f.pending.Reset()
	}
	limit := len(text)
	if delta {
		limit -= transcriptLookahead
		for !utf8.RuneStart(text[limit]) {
			limit--
		}
	}
	var out strings.Builder
	for pos := 0; ; {
		if pos >= limit {
			f.pending.WriteString(text[pos:])
			return out.String()
		}
		if f.end != "" {
			pos += f.skip(text[pos:], limit-pos)
			continue
		}
		m := transcriptMarker.FindStringSubmatchIndex(text[pos:])
		if m == nil || pos+m[0] >= limit {
			f.pending.WriteString(text[limit:])
			if out.Len() == 0 {
				return text[pos:limit]
			}
			out.WriteString(text[pos:limit])
			return out.String()
		}
		out.WriteString(text[pos : pos+m[0]])
		marker := text[pos+m[0] : pos+m[1]]
		kind, end := transcriptRegion(text[pos:], m)
		pos += m[1]
		if types.has(kind) {
			out.WriteString(marker)
			continue
		}
		if end == `"` {
			out.WriteString(marker) // preserve the field name and opening quote
		}
		f.end = end
		switch kind {
		case "image":
			out.WriteString("[图片已省略]")
		case "video":
			out.WriteString("[视频已省略]")
		default:
			out.WriteString("[代码已省略]")
		}
	}
}
