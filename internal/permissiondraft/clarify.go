package permissiondraft

import (
	"regexp"
	"strings"
)

const (
	StatusReady   = "ready"
	StatusClarify = "clarify"
)

// Result carries either a verified draft or questions to resolve the instruction.
type Result struct {
	Status    string     `json:"status"`
	Draft     *Draft     `json:"draft,omitempty"`
	Questions []Question `json:"questions,omitempty"`
}

// Question describes one field that the user can resolve before trying again.
type Question struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
	Text   string `json:"text"`
}

const (
	missing     = "missing"
	ambiguous   = "ambiguous"
	outOfRange  = "out_of_range"
	unsupported = "unsupported"
)

const (
	diagnosticNumber = `(?:-?[0-9]+(?:\.[0-9]+)?|zero|one|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|(?:twenty|thirty|forty|fifty|sixty|seventy|eighty|ninety)(?:[- ](?:one|two|three|four|five|six|seven|eight|nine))?|a few|several|some|many|unlimited)`
	diagnosticRange  = diagnosticNumber + `(?P<range>(?: (?:to|or|and) | *- *)` + diagnosticNumber + `)?`
	diagnosticCap    = `(?:^| )(?:with )?(?:at most |up to |a maximum of |a cap of |between )?(?P<number>` + diagnosticRange + `) (?:attempts?|try|tries|requests?)\b`
	diagnosticTime   = `(?:^| )(?:for (?:a )?)?(?:between )?(?P<number>` + diagnosticRange + `)(?: |-)\b(?P<unit>minutes?|seconds?|hours?|days?|weeks?)\b`
)

var (
	diagnosticAttempt       = regexp.MustCompile(diagnosticCap)
	diagnosticMinute        = regexp.MustCompile(diagnosticTime)
	diagnosticActor         = regexp.MustCompile(`\b(?:codex|claude)\b`)
	diagnosticPrefix        = regexp.MustCompile(`^(?:` + draftAgent + `|` + draftQuestion + `)`)
	diagnosticCommand       = regexp.MustCompile(`\b(?:list|show|enumerate|read|get|check|look up|find|retrieve|verify|validate|confirm|delete|create|revoke|write|modify|deploy|send|fetch|run|access|use)\b`)
	diagnosticGrant         = regexp.MustCompile(`^(?:please )?` + draftGrant + `(?: |$)`)
	diagnosticAction        = regexp.MustCompile(`^` + draftAction + `$`)
	diagnosticActionMention = regexp.MustCompile(`\b` + draftAction + `\b`)
	diagnosticChoice        = regexp.MustCompile(`\b(?:or|and)\b`)
)

func clarificationQuestions(text string) []Question {
	// These patterns are used only for diagnostics. They cannot produce a draft
	// or make an instruction eligible to be sent to the model.
	if len(text) > InputLimit {
		return []Question{{"instruction", unsupported, "Can you shorten the request to 280 bytes or fewer? Include one supported agent, one action, an attempt limit, and a duration."}}
	}
	text = strings.Join(strings.Fields(strings.ToLower(text)), " ")
	text = strings.NewReplacer("–", "-", "—", "-", "−", "-").Replace(text)
	text = strings.TrimRight(text, ".!?")

	attempts, attemptStart := quantityReason(text, diagnosticAttempt, 10)
	minutes, minuteStart := quantityReason(text, diagnosticMinute, 15)
	// A fronted limit belongs to the budget, not the agent and action phrase.
	// Keep the full request for quantity checks so duplicate limits still count.
	if front, rest, ok := strings.Cut(text, ", "); ok && frontedBudget(front) {
		text = rest
		_, attemptStart = quantityReason(text, diagnosticAttempt, 10)
		_, minuteStart = quantityReason(text, diagnosticMinute, 15)
	}
	actionArea := strings.Trim(text[:min(attemptStart, minuteStart)], " ,")
	actionArea = strings.TrimSuffix(actionArea, " and")
	agent, action := agentAndActionReasons(actionArea)
	if len(diagnosticActionMention.FindAllStringIndex(text, 2)) > 1 {
		action = ambiguous
	}

	var questions []Question
	if agent != "" {
		questions = append(questions, Question{"agent", agent, "Which single agent should receive permission, Codex or Claude?"})
	}
	if action != "" {
		questions = append(questions, Question{"action", action, "Which one action should the agent take? Choose listing OpenAI models, reading the GitHub login, reading the GitLab username, or verifying the Cloudflare token."})
	}
	if attempts != "" {
		questions = append(questions, Question{"attempts", attempts, "What is the maximum number of attempts? Use a whole number from 1 to 10."})
	}
	if minutes != "" {
		questions = append(questions, Question{"minutes", minutes, "How many whole minutes should access last? Use a number from 1 to 15."})
	}
	if len(questions) == 0 {
		return []Question{instructionQuestion()}
	}
	return questions
}

func frontedBudget(text string) bool {
	return strings.HasPrefix(text, "for ") && diagnosticMinute.FindString(text) == text ||
		strings.HasPrefix(text, "with ") && diagnosticAttempt.FindString(text) == text
}

func instructionQuestion() Question {
	return Question{"instruction", unsupported, "Can you restate the request in a single sentence with one supported agent, one action, an attempt limit, and a duration? Leave credentials and other details out."}
}

func agentAndActionReasons(text string) (string, string) {
	command := diagnosticCommand.FindStringIndex(text)
	prefix := text
	if command != nil {
		prefix = text[:command[0]]
	}
	actors := diagnosticActor.FindAllStringIndex(prefix, 2)
	matchedPrefix := diagnosticPrefix.FindStringIndex(text + " ")
	var agent string
	switch {
	case len(actors) > 1:
		agent = ambiguous
	case matchedPrefix != nil:
		if len(prefix) > matchedPrefix[1] {
			switch tail := strings.TrimSpace(prefix[matchedPrefix[1]:]); {
			case diagnosticChoice.MatchString(tail):
				agent = ambiguous
			case command != nil && tail != "":
				agent = unsupported
			}
		}
	case diagnosticChoice.MatchString(prefix) && (len(actors) != 0 || diagnosticGrant.MatchString(prefix)):
		agent = ambiguous
	case len(actors) == 1 || diagnosticGrant.MatchString(prefix) && strings.TrimSpace(diagnosticGrant.ReplaceAllString(prefix, "")) != "":
		agent = unsupported
	case strings.TrimSpace(prefix) != "" && command != nil:
		agent = unsupported
	default:
		agent = missing
	}

	action := text
	if command != nil && (matchedPrefix == nil || agent != "") {
		action = text[command[0]:]
	} else if matchedPrefix != nil && agent != ambiguous {
		action = (text + " ")[matchedPrefix[1]:]
	} else if command == nil && diagnosticGrant.MatchString(text) {
		action = ""
	}
	action = strings.TrimSpace(action)
	switch {
	case action == "" || action == "to":
		return agent, missing
	case diagnosticAction.MatchString(action):
		return agent, ""
	case diagnosticChoice.MatchString(action):
		return agent, ambiguous
	default:
		return agent, unsupported
	}
}

func quantityReason(text string, pattern *regexp.Regexp, limit int) (string, int) {
	matches := pattern.FindAllStringSubmatchIndex(text, 2)
	if len(matches) == 0 {
		return missing, len(text)
	}
	match := matches[0]
	start := match[0]
	if len(matches) > 1 || match[2*pattern.SubexpIndex("range")] >= 0 {
		return ambiguous, start
	}
	number := pattern.SubexpIndex("number") * 2
	value := text[match[number]:match[number+1]]
	switch value {
	case "a few", "several", "some", "many":
		return ambiguous, start
	}
	if unit := pattern.SubexpIndex("unit"); unit >= 0 && !strings.HasPrefix(text[match[2*unit]:match[2*unit+1]], "minute") {
		return unsupported, start
	}
	if parsed := draftNumber(value); parsed < 1 || parsed > limit {
		return outOfRange, start
	}
	return "", start
}
