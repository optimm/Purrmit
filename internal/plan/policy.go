package plan

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	planSchema    = "v1"
	githubService = "github"
	actionVersion = "v1"
)

var (
	repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+$`)
	humanIdentity  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]*$`)
	profileName    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
)

// ValidProfileName reports whether a name can identify a workspace profile.
func ValidProfileName(name string) bool {
	return profileName.MatchString(name)
}

// Clone returns a copy with independent permission slices.
func (p Policy) Clone() Policy {
	p.HumanPerform = copyNames(p.HumanPerform)
	p.HumanDelegate = copyNames(p.HumanDelegate)
	p.Roles = cloneRoles(p.Roles)
	p.Actions = cloneActions(p.Actions)
	return p
}

// Validate checks that every permission in an exact plan still fits policy.
// Callers handling an active grant must also check its deadline.
func Validate(p Plan, policy Policy) error {
	if p.Schema != planSchema || p.Service != githubService {
		return errors.New("unsupported plan schema or service")
	}
	if p.ProfileName != "" && !ValidProfileName(p.ProfileName) {
		return errors.New("invalid plan profile name")
	}
	if !validHuman(p.Creator) || policy.Human != p.Creator {
		return errors.New("plan creator is outside the current human policy")
	}
	if !validResource(p.Resource) || p.Resource != policy.Resource {
		return errors.New("plan repository or PR is outside the current resource policy")
	}
	if p.Duration <= 0 || p.Duration > policy.MaxDuration || !validDeadline(p.Deadline) {
		return errors.New("plan duration or deadline is outside the current time policy")
	}
	if p.Cap <= 0 || p.Cap > policy.MaxCap {
		return errors.New("plan request cap is outside the current policy")
	}

	if IsHumanOnly(p) {
		perform := p.Roles[0].Perform
		if !within(perform, policy.HumanPerform) {
			return errors.New("plan actions exceed current human perform rights")
		}
		if slices.Contains(perform, ChecksList) && !slices.Contains(perform, PRRead) {
			return errors.New("check listing requires a PR read to pin the head")
		}
		return validateActions(p.Actions, perform, policy.Actions)
	}
	delegated, err := validateRoles(p.Roles, policy)
	if err != nil {
		return err
	}
	return validateActions(p.Actions, delegated, policy.Actions)
}

// IsHumanOnly identifies the direct human role shape. Validate checks its scope.
func IsHumanOnly(p Plan) bool {
	if len(p.Roles) != 1 || !validHuman(p.Creator) {
		return false
	}
	role := p.Roles[0]
	return role.ID == p.Creator && role.Parent == "" && len(role.Delegate) == 0 && len(role.Perform) > 0
}

func validHuman(id string) bool {
	return humanIdentity.MatchString(id) && !strings.EqualFold(id, Coordinator) &&
		!strings.EqualFold(id, PRReader) && !strings.EqualFold(id, CheckReader)
}

func validResource(resource Resource) bool {
	_, name, _ := strings.Cut(resource.Repo, "/")
	return resource.PR > 0 && name != "." && name != ".." && repositoryName.MatchString(resource.Repo)
}

func validDeadline(deadline time.Time) bool {
	year := deadline.UTC().Year()
	return !deadline.IsZero() && year >= 0 && year <= 9999
}

func validateRoles(roles []Role, policy Policy) ([]string, error) {
	roleIndex, err := indexRoles(roles)
	if err != nil {
		return nil, err
	}
	ceilings, err := indexRoles(policy.Roles)
	if err != nil {
		return nil, fmt.Errorf("current policy: %w", err)
	}
	coordinator, ok := roleIndex[Coordinator]
	if !ok || coordinator.Parent != "" || len(coordinator.Perform) != 0 {
		return nil, errors.New("plan requires a root coordinator with delegate-only scope")
	}

	var delegated []string
	for _, role := range roles {
		ceiling, ok := ceilings[role.ID]
		if !ok || role.Parent != ceiling.Parent ||
			!within(role.Perform, ceiling.Perform) || !within(role.Delegate, ceiling.Delegate) {
			return nil, fmt.Errorf("role %q exceeds its current policy ceiling", role.ID)
		}
		if role.ID == Coordinator {
			continue
		}
		action := childAction(role.ID)
		if action == "" || role.Parent != Coordinator || len(role.Delegate) != 0 ||
			len(role.Perform) != 1 || role.Perform[0] != action {
			return nil, fmt.Errorf("invalid scope for child role %q", role.ID)
		}
		delegated = append(delegated, action)
	}
	if len(delegated) == 0 || len(delegated) != len(coordinator.Delegate) ||
		!within(delegated, coordinator.Delegate) || !within(coordinator.Delegate, policy.HumanDelegate) {
		return nil, errors.New("coordinator delegation must match child scope and current human delegation rights")
	}
	if slices.Contains(delegated, ChecksList) && !slices.Contains(delegated, PRRead) {
		return nil, errors.New("check listing requires a PR read to pin the head")
	}
	return delegated, nil
}

func indexRoles(roles []Role) (map[string]Role, error) {
	index := make(map[string]Role, len(roles))
	for _, role := range roles {
		if _, exists := index[role.ID]; exists {
			return nil, fmt.Errorf("duplicate role %q", role.ID)
		}
		index[role.ID] = role
	}
	return index, nil
}

func childAction(role string) string {
	switch role {
	case PRReader:
		return PRRead
	case CheckReader:
		return ChecksList
	default:
		return ""
	}
}

func within(requested, allowed []string) bool {
	for _, item := range requested {
		if !slices.Contains(allowed, item) {
			return false
		}
	}
	return true
}

func validateActions(actions []Action, scope []string, ceilings []Action) error {
	allowed := make(map[[2]string]Action, len(ceilings))
	for _, ceiling := range ceilings {
		key := [2]string{ceiling.Name, ceiling.Version}
		if _, exists := allowed[key]; exists {
			return fmt.Errorf("duplicate action %q at version %q in current policy", ceiling.Name, ceiling.Version)
		}
		allowed[key] = ceiling
	}
	if len(actions) != len(scope) {
		return errors.New("plan actions must match the approved role scope")
	}
	seen := make(map[string]bool, len(actions))
	for _, action := range actions {
		if seen[action.Name] || !slices.Contains(scope, action.Name) || action.Version != actionVersion {
			return fmt.Errorf("duplicate, unsupported or out-of-scope action %q at version %q", action.Name, action.Version)
		}
		seen[action.Name] = true
		ceiling, ok := allowed[[2]string{action.Name, action.Version}]
		if !ok || !validFields(action) || !within(action.Fields, ceiling.Fields) {
			return fmt.Errorf("response fields for action %q exceed the supported schema or current policy", action.Name)
		}
	}
	return nil
}

func validFields(action Action) bool {
	var supported []string
	switch action.Name {
	case PRRead:
		supported = []string{"title", "draft", "head"}
	case ChecksList:
		supported = []string{"name", "status"}
	}
	if len(action.Fields) == 0 || !within(action.Fields, supported) {
		return false
	}
	seen := make(map[string]bool, len(action.Fields))
	for _, field := range action.Fields {
		if seen[field] {
			return false
		}
		seen[field] = true
	}
	return true
}
