package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/optimm/Purrmit/desktop/internal/mcpconfig"
	"github.com/optimm/Purrmit/internal/agentprofile"
)

var (
	errAgentCheckFailed     = errors.New("Could not safely read the launcher configuration. Review the configuration and try again")
	errAgentConnectCanceled = errors.New("MCP configuration canceled")
	errAgentConnectDialog   = errors.New("Could not open the native MCP configuration dialog")
	errAgentConnectPath     = errors.New("Could not locate an absolute launcher configuration path")
	errAgentConnectChanged  = errors.New("The saved profile changed. Refresh profiles and try again")
	errAgentConnectConflict = errors.New("The launcher configuration changed or conflicts with this MCP entry. Review the configuration and try again")
	errAgentConnectInvalid  = errors.New("The launcher configuration could not be safely updated. Review it and use the manual MCP configuration if appropriate")
	errAgentConnectFailed   = errors.New("Could not safely update the launcher configuration")
)

// ConnectAgentProfile installs a launcher entry after native confirmation.
// It returns true for a new entry and false for an already configured entry.
func (a *App) ConnectAgentProfile(name string) (bool, error) {
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.vault == nil || a.vault.confirm == nil || a.ctx.Err() != nil {
		return false, agentprofile.ErrUnavailable
	}
	profile, err := agentprofile.Load(name)
	if err != nil {
		return false, err
	}
	executable, err := a.AgentExecutable()
	if err != nil {
		return false, err
	}
	config, defaultHome, err := a.agentConfigPath(profile.Agent)
	if err != nil {
		return false, err
	}
	launcher := "Codex CLI"
	if profile.Agent == agentprofile.AgentClaude {
		launcher = "Claude Code"
	}
	message := fmt.Sprintf("Add the MCP entry for profile %s to %s?\n\nConfiguration file: %q\nPurrmit executable: %q\n\nUse Connect for credentials added in the desktop Vault. For a CLI-added credential, cancel and use the manual configuration. Saving this entry grants no access.", profile.Name, launcher, config, executable)
	if profile.Agent == agentprofile.AgentClaude {
		message += "\n\nYour project may share or commit .mcp.json. The entry contains the absolute local app path and no secret."
	}
	if a.ctx.Err() != nil {
		return false, agentprofile.ErrUnavailable
	}
	confirmed, err := a.vault.confirm("Connect agent profile "+profile.Name+"?", message, "Add MCP Entry")
	if err != nil {
		return false, errAgentConnectDialog
	}
	if !confirmed {
		return false, errAgentConnectCanceled
	}
	if a.ctx.Err() != nil {
		return false, agentprofile.ErrUnavailable
	}
	// Profile equality includes the generation, so recreation under the same name requires fresh confirmation.
	current, err := agentprofile.Load(profile.Name)
	if err != nil || current != profile {
		return false, errAgentConnectChanged
	}
	if defaultHome != "" && mcpconfig.EnsureDefaultCodexDir(defaultHome) != nil {
		return false, errAgentConnectFailed
	}
	added, err := mcpconfig.Install(profile.Agent, config, profile.Name, executable)
	switch {
	case err == nil:
		return added, nil
	case errors.Is(err, mcpconfig.ErrConflict):
		return false, errAgentConnectConflict
	case errors.Is(err, mcpconfig.ErrInvalid):
		return false, errAgentConnectInvalid
	default:
		return false, errAgentConnectFailed
	}
}

// CheckAgentProfile reads the launcher entry for the running desktop executable.
func (a *App) CheckAgentProfile(name string) (string, error) {
	a.vaultMu.Lock()
	defer a.vaultMu.Unlock()
	if a.ctx.Err() != nil {
		return "", agentprofile.ErrUnavailable
	}
	profile, err := agentprofile.Load(name)
	if err != nil {
		return "", err
	}
	executable, err := a.AgentExecutable()
	if err != nil {
		return "", err
	}
	config, _, err := a.agentConfigPath(profile.Agent)
	if err != nil {
		return "", err
	}
	if a.ctx.Err() != nil {
		return "", agentprofile.ErrUnavailable
	}
	current, err := agentprofile.Load(profile.Name)
	if err != nil || current != profile {
		return "", errAgentConnectChanged
	}
	status, err := mcpconfig.Check(profile.Agent, config, profile.Name, executable)
	if err != nil {
		return "", errAgentCheckFailed
	}
	return status, nil
}

func (a *App) agentConfigPath(agent string) (config, defaultHome string, err error) {
	if agent == agentprofile.AgentClaude {
		if a.chooseMCPProject == nil {
			return "", "", errAgentConnectDialog
		}
		project, err := a.chooseMCPProject()
		if err != nil {
			return "", "", errAgentConnectDialog
		}
		if project == "" {
			return "", "", errAgentConnectCanceled
		}
		if !filepath.IsAbs(project) {
			return "", "", errAgentConnectPath
		}
		config = filepath.Join(project, ".mcp.json")
	} else {
		codexHome := os.Getenv("CODEX_HOME")
		if codexHome == "" {
			defaultHome, err = os.UserHomeDir()
			if err != nil || !filepath.IsAbs(defaultHome) {
				return "", "", errAgentConnectPath
			}
			codexHome = filepath.Join(defaultHome, ".codex")
		}
		if !filepath.IsAbs(codexHome) {
			return "", "", errAgentConnectPath
		}
		config = filepath.Join(codexHome, "config.toml")
	}
	return config, defaultHome, nil
}
