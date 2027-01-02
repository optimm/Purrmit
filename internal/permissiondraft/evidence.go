package permissiondraft

import (
	"regexp"
	"strings"
)

// EvidenceSpan is a half-open range of Unicode code point offsets in the original request.
type EvidenceSpan [2]int

// EvidenceSpans returns source ranges for suggestions awaiting confirmation.
// The values contain offsets only. Unresolved fields have empty lists.
func (s Suggestion) EvidenceSpans() map[string][]EvidenceSpan {
	out := make(map[string][]EvidenceSpan, 4)
	for _, field := range []string{"agent", "action", "attempts", "minutes"} {
		out[field] = append([]EvidenceSpan{}, s.evidence[field]...)
	}
	return out
}

// sourceText keeps a source range for each byte of the ASCII matching text.
type sourceText struct {
	text   string
	points []EvidenceSpan
}

var interpretPunctuation = strings.NewReplacer("’", "'", "–", "-", "—", "-", "−", "-")

func normalizeSource(text string) sourceText {
	var result sourceText
	var normalized strings.Builder
	var pendingSpace EvidenceSpan
	// The vocabulary gate has already checked that substitutions produce ASCII
	// and that spaces are the only whitespace in the request.
	for index, char := range []rune(text) {
		if char == ' ' {
			if pendingSpace[1] == 0 {
				pendingSpace[0] = index
			}
			pendingSpace[1] = index + 1
			continue
		}
		if pendingSpace[1] != 0 && normalized.Len() != 0 {
			normalized.WriteByte(' ')
			result.points = append(result.points, pendingSpace)
		}
		pendingSpace = EvidenceSpan{}
		normalized.WriteString(strings.ToLower(interpretPunctuation.Replace(string(char))))
		result.points = append(result.points, EvidenceSpan{index, index + 1})
	}
	result.text = normalized.String()
	return result
}

func (source sourceText) rangeAt(start, end int) EvidenceSpan {
	return EvidenceSpan{source.points[start][0], source.points[end-1][1]}
}

func (source sourceText) slice(start, end int) sourceText {
	return sourceText{source.text[start:end], source.points[start:end]}
}

func (source sourceText) upperBounds() sourceText {
	matches := interpretUpper.FindAllStringIndex(source.text, -1)
	if len(matches) == 0 {
		return source
	}
	var normalized strings.Builder
	var result sourceText
	cursor := 0
	for _, match := range matches {
		start, end := match[0], match[1]
		normalized.WriteString(source.text[cursor:start])
		result.points = append(result.points, source.points[cursor:start]...)
		normalized.WriteString("at most")
		span := source.rangeAt(start, end)
		for range "at most" {
			result.points = append(result.points, span)
		}
		cursor = end
	}
	normalized.WriteString(source.text[cursor:])
	result.points = append(result.points, source.points[cursor:]...)
	result.text = normalized.String()
	return result
}

func (source sourceText) clauses() []sourceText {
	return source.split(interpretSentence)
}

func (source sourceText) split(separator *regexp.Regexp) []sourceText {
	var parts []sourceText
	start := 0
	for _, match := range separator.FindAllStringIndex(source.text, -1) {
		parts = append(parts, source.slice(start, match[0]).trimSpaces())
		start = match[1]
	}
	return append(parts, source.slice(start, len(source.text)).trimSpaces())
}

func (source sourceText) trimSpaces() sourceText {
	withoutLeading := strings.TrimLeft(source.text, " ")
	end := len(strings.TrimRight(withoutLeading, " "))
	start := len(source.text) - len(withoutLeading)
	return source.slice(start, start+end)
}

type limitEvidence struct {
	value int
	span  EvidenceSpan
}

var (
	interpretAgentRole        = regexp.MustCompile(`\b(?:allow|ask|authorize|can|could|have|let|may|need|permit|want|would like|i'd like) (?:please )?(?P<actor>codex(?: cli)?|claude(?: code)?)\b|^(?:please )?(?P<actor>codex(?: cli)?|claude(?: code)?)\b,? (?:please )?(?:(?:can|may|should|will) |(?:to )?(?:check|enumerate|find|get|list|look up|read|retrieve|see|show|validate|verify)\b)`)
	interpretActorName        = regexp.MustCompile(`\b(?:codex(?: cli)?|claude(?: code)?)\b`)
	interpretActionFragment   = regexp.MustCompile(`,| (?:along with|and|also|as well as|but|or|plus|then) `)
	interpretModelRelation    = regexp.MustCompile(`\b(?:openai (?:available )?models?|models? (?:openai offers?|(?:available )?(?:from|on) openai))\b`)
	interpretListIntent       = regexp.MustCompile(`\b(?:check|enumerate|find|get|know|list|look up|see|show)\b`)
	interpretWhoIntent        = regexp.MustCompile(`\b(?:handle|login|user ?name|who (?:am i|i am|we are|are we) (?:currently )?(?:authenticated|signed in)|which account)\b`)
	interpretCatalog          = regexp.MustCompile(`\b(?:openai models?|models? (?:from|on) openai)\b`)
	interpretListReference    = regexp.MustCompile(`\b(?:enumerate|list|show) (?:these|those|them|the models)\b`)
	interpretExpiryCheck      = regexp.MustCompile(`\bcheck (?:if|whether)\b.*\bexpires?\b`)
	interpretValidityQuestion = regexp.MustCompile(`^(?:is|does) `)
	interpretValidityRequest  = regexp.MustCompile(`\b(?:check|confirm|know|tell|validate|verify)\b`)
)

func agentEvidence(source sourceText) (string, []EvidenceSpan) {
	name := uniqueMention(source.text, interpretActorName)
	if name == "" {
		return "", nil
	}
	for _, clause := range source.clauses() {
		if interpretPast.MatchString(clause.text) {
			continue
		}
		role := interpretAgentRole.FindStringSubmatchIndex(clause.text)
		if role == nil {
			continue
		}
		for i, group := range interpretAgentRole.SubexpNames() {
			if group == "actor" && role[2*i] >= 0 {
				agent, _, _ := strings.Cut(name, " ")
				return agent, []EvidenceSpan{clause.rangeAt(role[2*i], role[2*i+1])}
			}
		}
	}
	return "", nil
}

func actionEvidence(source sourceText) (string, []EvidenceSpan) {
	action := uniqueMention(source.text, interpretAction)
	if action == "" {
		return "", nil
	}
	clauses := source.clauses()
	for i, clause := range clauses {
		// Verify the action and its target within a single request fragment.
		parts := clause.split(interpretActionFragment)
		for _, part := range parts {
			provider := interpretAction.FindStringIndex(part.text)
			if provider == nil || interpretPast.MatchString(part.text) {
				continue
			}
			if direct := diagnosticActionMention.FindStringIndex(part.text); direct != nil {
				return action, []EvidenceSpan{part.rangeAt(direct[0], direct[1])}
			}
			switch action {
			case "openai":
				models := interpretModelRelation.FindStringIndex(part.text)
				intent := interpretListIntent.FindStringIndex(part.text)
				if models != nil && intent != nil && !interpretIdentity.MatchString(part.text) {
					return action, []EvidenceSpan{part.covering(provider, models, intent)}
				}
				// A request to list the catalog can point to the immediately
				// preceding sentence, but must explicitly refer back to it.
				if catalog := interpretCatalog.FindStringIndex(part.text); catalog != nil && i+1 < len(clauses) {
					next := clauses[i+1]
					if ref := interpretListReference.FindStringIndex(next.text); ref != nil &&
						!interpretPast.MatchString(next.text) && (interpretRequest.MatchString(next.text) || ref[0] == 0) {
						return action, []EvidenceSpan{part.rangeAt(catalog[0], catalog[1]), next.rangeAt(ref[0], ref[1])}
					}
				}
			case "github", "gitlab":
				identity := interpretWhoIntent.FindStringIndex(part.text)
				if identity != nil && !interpretModels.MatchString(part.text) {
					if intent := interpretCommand.FindStringIndex(part.text); intent != nil {
						return action, []EvidenceSpan{part.covering(provider, identity, intent)}
					}
					if intent := interpretRequest.FindStringIndex(part.text); intent != nil {
						return action, []EvidenceSpan{part.covering(provider, identity, intent)}
					}
				}
			case "cloudflare":
				token := interpretTokenWord.FindStringIndex(part.text)
				expiry := interpretExpiryCheck.FindStringIndex(part.text)
				intent := interpretValidityRequest.FindStringIndex(part.text)
				if token != nil && expiry != nil {
					return action, []EvidenceSpan{part.covering(provider, token, expiry)}
				}
				if intent == nil {
					intent = interpretValidityQuestion.FindStringIndex(part.text)
				}
				if token != nil && intent != nil {
					if validity := interpretVerify.FindStringIndex(part.text); validity != nil {
						return action, []EvidenceSpan{part.covering(provider, token, intent, validity)}
					}
				}
			}
		}
	}
	return "", nil
}

func (source sourceText) covering(matches ...[]int) EvidenceSpan {
	start, end := matches[0][0], matches[0][1]
	for _, match := range matches[1:] {
		start, end = min(start, match[0]), max(end, match[1])
	}
	return source.rangeAt(start, end)
}

func quantitySpan(source sourceText, quantity *regexp.Regexp, match []int) EvidenceSpan {
	start := match[2*quantity.SubexpIndex("number")]
	if quantity == interpretAttemptLabel {
		start = match[0]
		for source.text[start] == ' ' || source.text[start] == ',' {
			start++
		}
	}
	return source.rangeAt(start, match[1])
}

func strictLimitEvidence(source sourceText, quantity *regexp.Regexp, value int) limitEvidence {
	match := quantity.FindStringSubmatchIndex(source.text)
	if match == nil {
		return limitEvidence{}
	}
	return limitEvidence{value, quantitySpan(source, quantity, match)}
}
