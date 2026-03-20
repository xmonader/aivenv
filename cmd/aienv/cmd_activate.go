package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xmonader/aienv/internal/config"
	"github.com/xmonader/aienv/internal/detect"
	"github.com/xmonader/aienv/internal/shim"
)

// detectShell returns "fish", "bash", or "zsh" based on flags and environment.
func detectShell() string {
	for _, arg := range os.Args[2:] {
		switch arg {
		case "--fish":
			return "fish"
		case "--bash":
			return "bash"
		case "--zsh":
			return "zsh"
		}
	}
	shell := os.Getenv("SHELL")
	if strings.HasSuffix(shell, "/fish") {
		return "fish"
	}
	return "bash"
}

func cmdActivate() {
	dir, _ := os.Getwd()
	aienvBin, _ := os.Executable()
	aienvBin, _ = filepath.Abs(aienvBin)

	proj := detect.DetectProject(dir)
	cfg := config.Load(dir)
	shimDir := filepath.Join(dir, ".aienv", "shims")
	sessionDir := filepath.Join(dir, ".aienv", "session")
	aienvDir := filepath.Join(dir, ".aienv")

	tools := detect.ToolsToShim(proj)

	// Apply config: add extra shims
	for _, name := range cfg.ExtraShims {
		tools = detect.AddTool(tools, name, cfg.CustomHints[name])
	}
	// Apply config: remove skipped shims
	tools = detect.RemoveTools(tools, cfg.SkipShims)
	// Apply config: custom hints
	for name, hint := range cfg.CustomHints {
		tools = detect.SetHint(tools, name, hint)
	}

	err := shim.GenerateShims(shimDir, aienvBin, tools, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aienv: failed to generate shims: %v\n", err)
		os.Exit(1)
	}

	// Determine status strings for output
	llmStatus := "off"
	if cfg.LLMEnabled != nil && !*cfg.LLMEnabled {
		llmStatus = "disabled (config)"
	} else if os.Getenv("OPENROUTER_API_KEY") != "" || os.Getenv("AIENV_LLM_API_KEY") != "" {
		llmStatus = "on"
	}

	configSources := "defaults"
	home, _ := os.UserHomeDir()
	if _, serr := os.Stat(filepath.Join(home, ".aienvrc")); serr == nil {
		configSources = "~/.aienvrc"
	}
	if _, serr := os.Stat(filepath.Join(dir, ".aienvrc")); serr == nil {
		configSources += " + .aienvrc"
	}

	shell := detectShell()
	if shell == "fish" {
		fmt.Print(generateFishActivation(aienvDir, aienvBin, sessionDir, dir, shimDir, proj.Type, tools, cfg, configSources, llmStatus))
	} else {
		fmt.Print(generateBashActivation(aienvDir, aienvBin, sessionDir, dir, shimDir, proj.Type, tools, cfg, configSources, llmStatus))
	}
}

func generateFishActivation(aienvDir, aienvBin, sessionDir, dir, shimDir, projType string, tools []detect.ToolInfo, cfg config.Config, configSources, llmStatus string) string {
	var b strings.Builder

	b.WriteString("# aienv activation script for fish — eval with: ./aienv activate | source\n")
	fmt.Fprintf(&b, `set -g _AIENV_OLD_PATH $PATH
set -g _AIENV_DIR "%s"
set -g _AIENV_BIN "%s"
set -gx AIENV_ACTIVE 1
set -gx AIENV_SESSION_DIR "%s"
set -gx AIENV_PROJECT_DIR "%s"
set -gx AIENV_PROJECT_TYPE "%s"
set -gx PATH "%s" $PATH
`, aienvDir, aienvBin, sessionDir, dir, projType, shimDir)

	fmt.Fprintf(&b, "\nmkdir -p \"%s\"\n", sessionDir)

	// cd hook
	cdHook := ""
	if cfg.CdBriefing {
		cdHook = `; and "$_AIENV_BIN" briefing (pwd) 2>/dev/null`
	}
	fmt.Fprintf(&b, `
function _aienv_cd --wraps cd
    builtin cd $argv%s
end
`, cdHook)

	// Helper functions
	fmt.Fprintf(&b, `
function aienv-exec
    if test (count $argv) -eq 0
        echo "usage: aienv-exec <command> [args...]" >&2
        return 1
    end
    set -l cmd $argv[1]
    set -e argv[1]
    set -l tmpout (mktemp)
    set -l real_cmd (begin; set -lx PATH $_AIENV_OLD_PATH; command -v $cmd 2>/dev/null; or echo $cmd; end)
    $real_cmd $argv >$tmpout 2>&1
    set -l ec $status
    set -lx AIENV_EXIT_CODE $ec
    "$_AIENV_BIN" compress --command="$cmd $argv" --exit-code=$ec <$tmpout
    rm -f $tmpout
    return $ec
end
abbr -a aie aienv-exec

function aienv-squeeze
    set -l label (test (count $argv) -gt 0; and echo $argv[1]; or echo stdin)
    "$_AIENV_BIN" compress --command="$label" --exit-code=0 </dev/stdin
end
abbr -a ais aienv-squeeze
`)

	// Deactivate
	b.WriteString(`
function deactivate
    set -gx PATH $_AIENV_OLD_PATH
    set -e AIENV_ACTIVE
    set -e AIENV_SESSION_DIR
    set -e AIENV_PROJECT_DIR
    set -e AIENV_PROJECT_TYPE
    set -e _AIENV_OLD_PATH
    set -e _AIENV_DIR
    set -e _AIENV_BIN
    functions -e _aienv_cd
    functions -e aienv-exec
    functions -e aienv-squeeze
    functions -e deactivate
    abbr -e aie
    abbr -e ais
end
`)

	// Activation messages
	fmt.Fprintf(&b, `
echo "aienv: %s project detected" >&2
echo "aienv: shimming %d commands" >&2
echo "aienv: config: %s" >&2
echo "aienv: LLM squeeze: %s" >&2
echo "aienv: ready" >&2
`, projType, len(tools), configSources, llmStatus)

	return b.String()
}

func generateBashActivation(aienvDir, aienvBin, sessionDir, dir, shimDir, projType string, tools []detect.ToolInfo, cfg config.Config, configSources, llmStatus string) string {
	cdHook := ` && "$_AIENV_BIN" briefing "$(pwd)" 2>/dev/null`
	if !cfg.CdBriefing {
		cdHook = ""
	}

	var b strings.Builder

	// Shell preamble
	b.WriteString("# aienv activation script — eval with: source <(aienv activate)\n")
	fmt.Fprintf(&b, `_AIENV_OLD_PATH="$PATH"
_AIENV_OLD_PS1="${PS1:-}"
_AIENV_DIR="%s"
_AIENV_BIN="%s"
export AIENV_ACTIVE=1
export AIENV_SESSION_DIR="%s"
export AIENV_PROJECT_DIR="%s"
export AIENV_PROJECT_TYPE="%s"
export PATH="%s:$PATH"
`, aienvDir, aienvBin, sessionDir, dir, projType, shimDir)

	fmt.Fprintf(&b, "\nmkdir -p \"%s\"\n", sessionDir)

	// cd hook
	fmt.Fprintf(&b, `
_aienv_cd() {
    builtin cd "$@"%s
}
alias cd='_aienv_cd'
`, cdHook)

	// Bash global hook (opt-in)
	fmt.Fprintf(&b, `
if [ "${AIENV_BASH_HOOK:-0}" = "1" ]; then
    _aienv_exec() {
        local cmd="${BASH_COMMAND%%%% *}"
        case "$cmd" in
            _aienv_*|deactivate|source|.|eval|exec|cd|export|unset|alias|unalias)
                return ;;
        esac
        if [ -x "%s/$cmd" ]; then
            return
        fi
        _AIENV_LAST_CMD="$BASH_COMMAND"
    }
    trap '_aienv_exec' DEBUG

    _aienv_old_prompt_command="${PROMPT_COMMAND:-}"
    _aienv_prompt_hook() {
        local ec=$?
        if [ -n "$_aienv_old_prompt_command" ]; then
            eval "$_aienv_old_prompt_command"
        fi
        _AIENV_LAST_CMD=""
    }
    PROMPT_COMMAND="_aienv_prompt_hook"
fi
`, shimDir)

	// Helper functions
	b.WriteString(`
aienv-exec() {
    if [ $# -eq 0 ]; then
        echo "usage: aienv-exec <command> [args...]" >&2
        return 1
    fi
    local cmd="$1"
    shift
    local tmpout
    tmpout=$(mktemp)
    local real_cmd
    real_cmd=$(PATH="$_AIENV_OLD_PATH" command -v "$cmd" 2>/dev/null || echo "$cmd")
    "$real_cmd" "$@" > "$tmpout" 2>&1
    local ec=$?
    AIENV_EXIT_CODE=$ec "$_AIENV_BIN" compress --command="$cmd $*" --exit-code=$ec < "$tmpout"
    rm -f "$tmpout"
    return $ec
}
alias aie='aienv-exec'

aienv-squeeze() {
    "$_AIENV_BIN" compress --command="${1:-stdin}" --exit-code=0 < /dev/stdin
}
alias ais='aienv-squeeze'
`)

	// Deactivate
	b.WriteString(`
deactivate() {
    export PATH="$_AIENV_OLD_PATH"
    PS1="$_AIENV_OLD_PS1"
    if [ "${AIENV_BASH_HOOK:-0}" = "1" ]; then
        trap - DEBUG
        PROMPT_COMMAND="$_aienv_old_prompt_command"
        unset _aienv_old_prompt_command _AIENV_LAST_CMD
    fi
    unset AIENV_ACTIVE AIENV_SESSION_DIR AIENV_PROJECT_DIR AIENV_PROJECT_TYPE AIENV_BASH_HOOK
    unset _AIENV_OLD_PATH _AIENV_OLD_PS1 _AIENV_DIR _AIENV_BIN
    unalias cd aie ais 2>/dev/null
    unset -f deactivate _aienv_cd _aienv_exec _aienv_prompt_hook aienv-exec aienv-squeeze
}
`)

	// Activation messages
	fmt.Fprintf(&b, `
PS1="(aienv) ${PS1:-}"
echo "aienv: %s project detected" >&2
echo "aienv: shimming %d commands" >&2
echo "aienv: config: %s" >&2
echo "aienv: LLM squeeze: %s" >&2
echo "aienv: ready" >&2
`, projType, len(tools), configSources, llmStatus)

	return b.String()
}
