package stage

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"mime"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/mxschmitt/playwright-go"

	"github.com/gleno/moviefilm/internal/film"
)

const (
	assetScheme         = "mf-asset://"
	maxCapturedAssetLen = 20 << 20
)

type _CapturedResponse struct {
	mime string
	body []byte
}

var (
	cssUrlPattern    = regexp.MustCompile(`(?i)url\(\s*(?:"([^"]*)"|'([^']*)'|([^)"'\s][^)]*))\s*\)`)
	cssImportPattern = regexp.MustCompile(`(?i)@import\s+(?:url\(\s*(?:"([^"]*)"|'([^']*)'|([^)"'\s][^)]*))\s*\)|"([^"]*)"|'([^']*)')([^;]*);`)
	pseudoPattern    = regexp.MustCompile(`:(focus-visible|hover|focus|active)(?:$|[^a-zA-Z0-9_-])`)
	pseudoReplace    = regexp.MustCompile(`:(focus-visible|hover|focus|active)`)
)

func (stage *Stage) noteResponse(response playwright.Response) {
	if stage.recordingNow() == nil {
		return
	}
	frame := response.Frame()
	if frame == nil || frame == stage.page.MainFrame() {
		return
	}
	status := response.Status()
	if status < 200 || status >= 300 {
		return
	}
	address := response.URL()
	if !isHttpUrl(address) {
		return
	}
	contentType := response.Headers()["content-type"]
	if !shouldCaptureAsset(address, contentType) {
		return
	}
	stage.assetWait.Add(1)
	go func() {
		defer stage.assetWait.Done()
		body, err := response.Body()
		if err != nil || len(body) == 0 || len(body) > maxCapturedAssetLen {
			return
		}
		stage.rememberAsset(address, cleanMime(contentType, address, body), body)
	}()
}

func (stage *Stage) rememberAsset(address string, mimeType string, body []byte) {
	normalized := stripFragment(address)
	stage.assetLock.Lock()
	defer stage.assetLock.Unlock()
	if stage.assetCache == nil {
		stage.assetCache = map[string]_CapturedResponse{}
	}
	stage.assetCache[normalized] = _CapturedResponse{mime: mimeType, body: body}
}

func (stage *Stage) lookupAsset(address string) (_CapturedResponse, bool) {
	normalized := stripFragment(address)
	stage.assetLock.Lock()
	found, ok := stage.assetCache[normalized]
	stage.assetLock.Unlock()
	if ok {
		return found, true
	}
	if !isHttpUrl(normalized) || stage.page == nil {
		return _CapturedResponse{}, false
	}
	apiResp, err := stage.page.Request().Get(normalized)
	if err != nil || apiResp == nil || !apiResp.Ok() {
		return _CapturedResponse{}, false
	}
	body, err := apiResp.Body()
	if err != nil || len(body) == 0 || len(body) > maxCapturedAssetLen {
		return _CapturedResponse{}, false
	}
	mimeType := cleanMime(apiResp.Headers()["content-type"], normalized, body)
	stage.rememberAsset(normalized, mimeType, body)
	return _CapturedResponse{mime: mimeType, body: body}, true
}

func isHttpUrl(address string) bool {
	return strings.HasPrefix(address, "http://") || strings.HasPrefix(address, "https://")
}

func stripFragment(address string) string {
	if hash := strings.IndexByte(address, '#'); hash >= 0 {
		return address[:hash]
	}
	return address
}

func splitFragment(address string) (string, string) {
	if hash := strings.IndexByte(address, '#'); hash >= 0 {
		return address[:hash], address[hash:]
	}
	return address, ""
}

func shouldCaptureAsset(address string, contentType string) bool {
	lowerType := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	if lowerType == "text/css" || strings.HasPrefix(lowerType, "image/") || strings.HasPrefix(lowerType, "font/") ||
		strings.HasPrefix(lowerType, "application/font") || strings.HasPrefix(lowerType, "application/x-font") ||
		lowerType == "application/vnd.ms-fontobject" {
		return true
	}
	parsed, err := url.Parse(address)
	if err != nil {
		return false
	}
	switch strings.ToLower(path.Ext(parsed.Path)) {
	case ".css", ".woff", ".woff2", ".ttf", ".otf", ".eot", ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".avif", ".ico":
		return true
	}
	return false
}

func cleanMime(contentType string, address string, body []byte) string {
	if mediaType := strings.TrimSpace(strings.Split(contentType, ";")[0]); mediaType != "" {
		return strings.ToLower(mediaType)
	}
	if parsed, err := url.Parse(address); err == nil {
		if ext := path.Ext(parsed.Path); ext != "" {
			if guessed := mime.TypeByExtension(ext); guessed != "" {
				return strings.ToLower(strings.TrimSpace(strings.Split(guessed, ";")[0]))
			}
		}
	}
	return strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(body), ";")[0]))
}

type _AssetResolver struct {
	stage  *Stage
	assets map[string]film.CassetteAsset
}

func (stage *Stage) resolveCassetteAssets(_ context.Context, events []film.CassetteEvent) map[string]film.CassetteAsset {
	resolver := &_AssetResolver{
		stage:  stage,
		assets: map[string]film.CassetteAsset{},
	}
	for index := range events {
		resolver.rewriteEvent(&events[index])
	}
	if len(resolver.assets) == 0 {
		return nil
	}
	return resolver.assets
}

func (resolver *_AssetResolver) storeUrl(rawUrl string) string {
	trimmed := strings.TrimSpace(rawUrl)
	if !isHttpUrl(trimmed) {
		return rawUrl
	}
	baseUrl, fragment := splitFragment(trimmed)
	captured, ok := resolver.stage.lookupAsset(baseUrl)
	if !ok {
		return rawUrl
	}
	sum := sha256.Sum256(captured.body)
	key := hex.EncodeToString(sum[:6])
	if _, exists := resolver.assets[key]; !exists {
		resolver.assets[key] = film.CassetteAsset{
			Mime: captured.mime,
			Data: base64.StdEncoding.EncodeToString(captured.body),
		}
	}
	return assetScheme + key + fragment
}

func (resolver *_AssetResolver) rewriteSrcset(srcset string) string {
	parts := strings.Split(srcset, ",")
	for index, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			continue
		}
		fields[0] = resolver.storeUrl(fields[0])
		parts[index] = strings.Join(fields, " ")
	}
	return strings.Join(parts, ", ")
}

func (resolver *_AssetResolver) rewriteCss(css string, baseUrl string, seen map[string]bool) string {
	// First inline any remaining @import rules (e.g. from cross-origin stylesheets).
	inlined := cssImportPattern.ReplaceAllStringFunc(css, func(match string) string {
		groups := cssImportPattern.FindStringSubmatch(match)
		if len(groups) < 7 {
			return match
		}
		href := firstNonEmpty(groups[1], groups[2], groups[3], groups[4], groups[5])
		media := strings.TrimSpace(groups[6])
		resolvedHref := resolveRelativeUrl(href, baseUrl)
		if !isHttpUrl(resolvedHref) || seen[resolvedHref] {
			return ""
		}
		captured, ok := resolver.stage.lookupAsset(resolvedHref)
		if !ok {
			return ""
		}
		nextSeen := copySeen(seen)
		nextSeen[resolvedHref] = true
		body := augmentCssPseudoSelectors(string(captured.body))
		body = resolver.rewriteCss(body, resolvedHref, nextSeen)
		if media != "" {
			return "@media " + media + " {\n" + body + "\n}"
		}
		return body
	})
	return cssUrlPattern.ReplaceAllStringFunc(inlined, func(match string) string {
		groups := cssUrlPattern.FindStringSubmatch(match)
		if len(groups) < 4 {
			return match
		}
		raw := strings.TrimSpace(firstNonEmpty(groups[1], groups[2], groups[3]))
		if raw == "" || strings.HasPrefix(raw, "data:") || strings.HasPrefix(raw, "blob:") || strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, assetScheme) {
			return match
		}
		resolved := resolveRelativeUrl(raw, baseUrl)
		stored := resolver.storeUrl(resolved)
		return `url("` + strings.ReplaceAll(stored, `"`, `\"`) + `")`
	})
}

func (resolver *_AssetResolver) rewriteEvent(event *film.CassetteEvent) {
	if event.Data == nil {
		return
	}
	switch event.Kind {
	case "snapshot":
		base, _ := event.Data["base"].(string)
		delete(event.Data, "base")
		if root, ok := event.Data["root"].(map[string]any); ok {
			resolver.rewriteNode(root, base)
		}
		if adopted, ok := event.Data["adopted"].([]any); ok {
			for index, item := range adopted {
				if css, ok := item.(string); ok {
					adopted[index] = resolver.rewriteCss(css, base, map[string]bool{})
				}
			}
		}
	case "mutation":
		if adds, ok := event.Data["adds"].([]any); ok {
			for _, item := range adds {
				entry, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if node, ok := entry["node"].(map[string]any); ok {
					resolver.rewriteNode(node, "")
				}
			}
		}
		if attrs, ok := event.Data["attrs"].([]any); ok {
			for _, item := range attrs {
				entry, ok := item.(map[string]any)
				if !ok {
					continue
				}
				name, _ := entry["name"].(string)
				value, isString := entry["value"].(string)
				if !isString {
					continue
				}
				entry["value"] = resolver.rewriteAttrValue("", name, value)
			}
		}
	case "css":
		if rule, ok := event.Data["rule"].(string); ok {
			event.Data["rule"] = resolver.rewriteCss(rule, "", map[string]bool{})
		}
		if text, ok := event.Data["text"].(string); ok {
			event.Data["text"] = resolver.rewriteCss(text, "", map[string]bool{})
		}
		if sheets, ok := event.Data["sheets"].([]any); ok {
			for index, item := range sheets {
				if css, ok := item.(string); ok {
					sheets[index] = resolver.rewriteCss(css, "", map[string]bool{})
				}
			}
		}
	}
}

func (resolver *_AssetResolver) rewriteNode(node map[string]any, base string) {
	tag, _ := node["tag"].(string)
	lowerTag := strings.ToLower(tag)
	if attrs, ok := node["attrs"].(map[string]any); ok {
		if linkCss, hasLinkCss := attrs["data-mf-link-css"].(string); hasLinkCss && linkCss != "" {
			delete(attrs, "data-mf-link-css")
			if captured, found := resolver.stage.lookupAsset(linkCss); found {
				seen := map[string]bool{linkCss: true}
				body := augmentCssPseudoSelectors(string(captured.body))
				node["css"] = resolver.rewriteCss(body, linkCss, seen)
			}
		}
		for name, raw := range attrs {
			value, ok := raw.(string)
			if !ok {
				continue
			}
			attrs[name] = resolver.rewriteAttrValue(lowerTag, name, value)
		}
	}
	if css, ok := node["css"].(string); ok && css != "" {
		node["css"] = resolver.rewriteCss(css, base, map[string]bool{})
	}
	if shadowStyles, ok := node["shadowStyles"].([]any); ok {
		for index, item := range shadowStyles {
			if css, ok := item.(string); ok {
				shadowStyles[index] = resolver.rewriteCss(css, base, map[string]bool{})
			}
		}
	}
	for _, listKey := range []string{"kids", "shadow"} {
		if list, ok := node[listKey].([]any); ok {
			for _, child := range list {
				if childMap, ok := child.(map[string]any); ok {
					resolver.rewriteNode(childMap, base)
				}
			}
		}
	}
}

func (resolver *_AssetResolver) rewriteAttrValue(lowerTag string, attrName string, value string) string {
	lowerName := strings.ToLower(attrName)
	switch lowerName {
	case "src", "poster", "data":
		return resolver.storeUrl(value)
	case "srcset":
		return resolver.rewriteSrcset(value)
	case "style":
		return resolver.rewriteCss(value, "", map[string]bool{})
	case "href", "xlink:href":
		if lowerTag == "image" || lowerTag == "use" || lowerTag == "feimage" || lowerTag == "link" {
			return resolver.storeUrl(value)
		}
	}
	return value
}

func resolveRelativeUrl(raw string, baseUrl string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || isHttpUrl(trimmed) || baseUrl == "" {
		return trimmed
	}
	base, err := url.Parse(baseUrl)
	if err != nil {
		return trimmed
	}
	ref, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	return base.ResolveReference(ref).String()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func copySeen(seen map[string]bool) map[string]bool {
	out := make(map[string]bool, len(seen)+1)
	for key, value := range seen {
		out[key] = value
	}
	return out
}

// augmentCssPseudoSelectors rewrites raw CSS (from cross-origin <link> stylesheets)
// so rules using :hover, :focus, :focus-visible, or :active also match .mf-* classes.
func augmentCssPseudoSelectors(css string) string {
	var out strings.Builder
	out.Grow(len(css))
	i := 0
	for i < len(css) {
		ch := css[i]
		// Preserve comments verbatim.
		if ch == '/' && i+1 < len(css) && css[i+1] == '*' {
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				out.WriteString(css[i:])
				break
			}
			out.WriteString(css[i : i+2+end+2])
			i += 2 + end + 2
			continue
		}
		// Find next '{' or ';'.
		start := i
		inQuote := byte(0)
		for i < len(css) {
			c := css[i]
			if inQuote != 0 {
				if c == '\\' && i+1 < len(css) {
					i += 2
					continue
				}
				if c == inQuote {
					inQuote = 0
				}
				i++
				continue
			}
			if c == '"' || c == '\'' {
				inQuote = c
				i++
				continue
			}
			if c == '/' && i+1 < len(css) && css[i+1] == '*' {
				end := strings.Index(css[i+2:], "*/")
				if end < 0 {
					i = len(css)
					break
				}
				i += 2 + end + 2
				continue
			}
			if c == '{' || c == ';' || c == '}' {
				break
			}
			i++
		}
		if i >= len(css) {
			out.WriteString(css[start:])
			break
		}
		delim := css[i]
		prelude := css[start:i]
		if delim == ';' || delim == '}' {
			out.WriteString(prelude)
			out.WriteByte(delim)
			i++
			continue
		}
		trimmedPrelude := strings.TrimSpace(prelude)
		if strings.HasPrefix(trimmedPrelude, "@") {
			// Grouping at-rule (@media, @supports, @layer, @container) vs non-selector at-rule (@keyframes, @font-face).
			out.WriteString(prelude)
			out.WriteByte('{')
			i++
			lowerPrelude := strings.ToLower(trimmedPrelude)
			if strings.HasPrefix(lowerPrelude, "@keyframes") || strings.HasPrefix(lowerPrelude, "@-webkit-keyframes") || strings.HasPrefix(lowerPrelude, "@font-face") || strings.HasPrefix(lowerPrelude, "@property") {
				blockEnd := findMatchingBrace(css, i)
				out.WriteString(css[i:blockEnd])
				i = blockEnd
			}
			continue
		}
		// Style rule selector prelude -> augment pseudo-classes, then copy declaration block verbatim.
		out.WriteString(augmentSelectorList(prelude))
		out.WriteByte('{')
		i++
		blockEnd := findMatchingBrace(css, i)
		out.WriteString(css[i:blockEnd])
		i = blockEnd
	}
	return out.String()
}

func findMatchingBrace(css string, start int) int {
	depth := 1
	inQuote := byte(0)
	i := start
	for i < len(css) && depth > 0 {
		c := css[i]
		if inQuote != 0 {
			if c == '\\' && i+1 < len(css) {
				i += 2
				continue
			}
			if c == inQuote {
				inQuote = 0
			}
			i++
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
		} else if c == '{' {
			depth++
		} else if c == '}' {
			depth--
		}
		i++
	}
	return i
}

func augmentSelectorList(prelude string) string {
	if !pseudoPattern.MatchString(prelude) {
		return prelude
	}
	leading := prelude[:len(prelude)-len(strings.TrimLeft(prelude, " \t\r\n"))]
	trimmed := strings.TrimSpace(prelude)
	parts := splitSelectorCommas(trimmed)
	var expanded []string
	for _, sel := range parts {
		expanded = append(expanded, sel)
		if pseudoPattern.MatchString(sel) {
			synthetic := replacePseudoClasses(sel)
			if synthetic != sel {
				expanded = append(expanded, synthetic)
			}
		}
	}
	return leading + strings.Join(expanded, ", ") + " "
}

func replacePseudoClasses(selector string) string {
	indices := pseudoReplace.FindAllStringSubmatchIndex(selector, -1)
	if len(indices) == 0 {
		return selector
	}
	var out strings.Builder
	last := 0
	for _, match := range indices {
		start, end := match[0], match[1]
		name := selector[match[2]:match[3]]
		// Skip longer pseudo-classes like :focus-within.
		if end < len(selector) && isIdentChar(selector[end]) {
			continue
		}
		out.WriteString(selector[last:start])
		out.WriteString(".mf-")
		out.WriteString(name)
		last = end
	}
	out.WriteString(selector[last:])
	return out.String()
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func splitSelectorCommas(input string) []string {
	var parts []string
	depthParen := 0
	depthBracket := 0
	var quote byte
	start := 0
	for i := 0; i < len(input); i++ {
		c := input[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			depthParen++
		case ')':
			if depthParen > 0 {
				depthParen--
			}
		case '[':
			depthBracket++
		case ']':
			if depthBracket > 0 {
				depthBracket--
			}
		case ',':
			if depthParen == 0 && depthBracket == 0 {
				parts = append(parts, strings.TrimSpace(input[start:i]))
				start = i + 1
			}
		}
	}
	if tail := strings.TrimSpace(input[start:]); tail != "" {
		parts = append(parts, tail)
	}
	return parts
}
