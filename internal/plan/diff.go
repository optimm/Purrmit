package plan

import (
	"fmt"
	"slices"
)

func permissionDiff(previous *Plan, current Plan) []string {
	var before Plan
	if previous != nil {
		before = *previous
	}
	var diff []string
	addChange := func(label, old, next string) {
		switch {
		case previous == nil:
			diff = append(diff, fmt.Sprintf("+ %s %s", label, next))
		case old != next:
			diff = append(diff, fmt.Sprintf("~ %s %s -> %s", label, old, next))
		}
	}
	addChange("schema", before.Schema, current.Schema)
	addChange("service", before.Service, current.Service)
	addChange("creator", before.Creator, current.Creator)
	addChange("resource", resourceText(before.Resource), resourceText(current.Resource))

	latestPermissions := permissionEntries(current)
	baselinePermissions := permissionEntries(before)
	for _, permission := range baselinePermissions {
		if _, found := slices.BinarySearch(latestPermissions, permission); !found {
			diff = append(diff, "- "+permission)
		}
	}
	for _, permission := range latestPermissions {
		if _, found := slices.BinarySearch(baselinePermissions, permission); !found {
			diff = append(diff, "+ "+permission)
		}
	}

	addChange("duration", before.Duration.String(), current.Duration.String())
	addChange("shared request cap", fmt.Sprint(before.Cap), fmt.Sprint(current.Cap))
	return diff
}

func permissionEntries(p Plan) []string {
	var entries []string
	if p.ProfileName != "" {
		entries = append(entries, "profile "+p.ProfileName)
	}
	for _, role := range p.Roles {
		if IsHumanOnly(p) {
			entries = append(entries, "direct human role "+role.ID)
		} else {
			entries = append(entries, "role "+role.ID)
		}
		if role.Parent != "" {
			entries = append(entries, fmt.Sprintf("delegation %s -> %s", role.Parent, role.ID))
		}
		for _, action := range role.Perform {
			entries = append(entries, fmt.Sprintf("%s performs %s", role.ID, action))
		}
		for _, action := range role.Delegate {
			entries = append(entries, fmt.Sprintf("%s delegates %s", role.ID, action))
		}
	}
	for _, action := range p.Actions {
		entries = append(entries, fmt.Sprintf("action %s (%s)", action.Name, action.Version))
		for _, field := range action.Fields {
			entries = append(entries, fmt.Sprintf("response field %s.%s", action.Name, field))
		}
	}
	slices.Sort(entries)
	return entries
}

func resourceText(resource Resource) string {
	return fmt.Sprintf("%s PR #%d", resource.Repo, resource.PR)
}
