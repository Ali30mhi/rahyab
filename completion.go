package main

import (
	"fmt"
	"strings"
)

var commands = []string{"doctor", "fix", "status", "undo", "mirrors", "completion", "version", "help"}

var flagNames = []string{"--yes", "--dry-run", "--print", "--force", "--no-proxy", "--offline",
	"--timeout=", "--mirrors=", "--no-color", "--test", "--json", "--help"}

const bashCompletion = `# rahyab bash completion. Load it with:
#   source <(rahyab completion bash)
# or save it:  rahyab completion bash | sudo tee /etc/bash_completion.d/rahyab
_rahyab() {
    local cur=${COMP_WORDS[COMP_CWORD]}
    local cmd=""
    local w skip=""
    for w in "${COMP_WORDS[@]:1:COMP_CWORD-1}"; do
        case "$w" in
            --timeout|--mirrors) skip=1 ;;
            =) ;;
            -*) skip="" ;;
            *) [[ -n $skip ]] && { skip=""; continue; }; cmd=$w; break ;;
        esac
    done
    local prev=${COMP_WORDS[COMP_CWORD-1]}
    # bash splits words at "=", so "--mirrors=x" arrives as "--mirrors" "=" "x".
    [[ $cur == "=" ]] && cur=""
    [[ $prev == "=" ]] && prev=${COMP_WORDS[COMP_CWORD-2]}
    case "$prev" in
        --mirrors) COMPREPLY=($(compgen -f -- "$cur")); return ;;
        --timeout) return ;;
    esac
    if [[ $cur == -* ]]; then
        COMPREPLY=($(compgen -W "{{FLAGS}}" -- "$cur"))
        [[ $COMPREPLY == *= ]] && compopt -o nospace 2>/dev/null
        return
    fi
    case "$cmd" in
        "") COMPREPLY=($(compgen -W "{{COMMANDS}}" -- "$cur")) ;;
        fix|status|undo|mirrors) COMPREPLY=($(compgen -W "{{TOOLS}}" -- "$cur")) ;;
        completion) COMPREPLY=($(compgen -W "bash zsh fish powershell" -- "$cur")) ;;
    esac
}
complete -F _rahyab rahyab
`

const zshCompletion = `#compdef rahyab
# rahyab zsh completion. Load it with:
#   source <(rahyab completion zsh)
# or save it as _rahyab in a directory on your $fpath.
_rahyab() {
    local -a cmds tools flags
    cmds=({{COMMANDS}})
    tools=({{TOOLS}})
    flags=({{FLAGS}})
    local cmd=""
    local w
    for w in ${words[2,CURRENT-1]}; do
        [[ $w != -* ]] && { cmd=$w; break }
    done
    if [[ $PREFIX == -* ]]; then
        compadd -S '' -- ${flags[(R)*=]}
        compadd -- ${flags:#*=}
        return
    fi
    case $cmd in
        "") compadd -- $cmds ;;
        fix|status|undo|mirrors) compadd -- $tools ;;
        completion) compadd -- bash zsh fish powershell ;;
    esac
}
if [[ $funcstack[1] == _rahyab ]]; then _rahyab "$@"; else compdef _rahyab rahyab; fi
`

const fishCompletion = `# rahyab fish completion. Load it with:
#   rahyab completion fish | source
# or save it:  rahyab completion fish > ~/.config/fish/completions/rahyab.fish
complete -c rahyab -f
complete -c rahyab -n "not __fish_seen_subcommand_from {{COMMANDS}}" -a "{{COMMANDS}}"
complete -c rahyab -n "__fish_seen_subcommand_from fix status undo mirrors" -a "{{TOOLS}}"
complete -c rahyab -n "__fish_seen_subcommand_from completion" -a "bash zsh fish powershell"
complete -c rahyab -s y -l yes -d "don't ask for confirmation"
complete -c rahyab -l dry-run -d "show what would change"
complete -c rahyab -l print -d "print the commands instead of running them"
complete -c rahyab -l force -d "undo: restore even if changed since"
complete -c rahyab -l no-proxy -d "test the direct connection"
complete -c rahyab -l offline -d "use the built-in or cached mirror list"
complete -c rahyab -l timeout -x -d "timeout per request"
complete -c rahyab -l mirrors -r -F -d "custom mirrors.json"
complete -c rahyab -l no-color -d "plain output"
complete -c rahyab -l json -d "doctor, status, mirrors: machine-readable output"
complete -c rahyab -l test -d "mirrors: probe them"
`

const powershellCompletion = `# rahyab PowerShell completion. Load it with:
#   rahyab completion powershell | Out-String | Invoke-Expression
# Add that line to $PROFILE to keep it.
Register-ArgumentCompleter -Native -CommandName rahyab, rahyab.exe -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
    $words = @($commandAst.CommandElements | Select-Object -Skip 1 | ForEach-Object { $_.ToString() })
    $cmd = $words | Where-Object { $_ -notlike '-*' -and $_ -ne $wordToComplete } | Select-Object -First 1
    if ($wordToComplete -like '-*') { $list = @({{FLAGS_PS}}) }
    elseif (-not $cmd) { $list = @({{COMMANDS_PS}}) }
    elseif ($cmd -in 'fix', 'status', 'undo', 'mirrors') { $list = @({{TOOLS_PS}}) }
    elseif ($cmd -eq 'completion') { $list = @('bash', 'zsh', 'fish', 'powershell') }
    else { $list = @() }
    $list | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
        [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
    }
}
`

func psList(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = "'" + s + "'"
	}
	return strings.Join(q, ", ")
}

func completionScript(shell string) (string, error) {
	var s string
	switch shell {
	case "bash":
		s = bashCompletion
	case "zsh":
		s = zshCompletion
	case "fish":
		s = fishCompletion
	case "powershell", "pwsh":
		s = powershellCompletion
	default:
		return "", fmt.Errorf("unknown shell %q (use: bash, zsh, fish, powershell)", shell)
	}
	r := strings.NewReplacer(
		"{{COMMANDS}}", strings.Join(commands, " "),
		"{{TOOLS}}", strings.Join(toolOrder, " "),
		"{{FLAGS}}", strings.Join(flagNames, " "),
		"{{COMMANDS_PS}}", psList(commands),
		"{{TOOLS_PS}}", psList(toolOrder),
		"{{FLAGS_PS}}", psList(flagNames),
	)
	return r.Replace(s), nil
}

func runCompletion(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: rahyab completion bash|zsh|fish|powershell")
	}
	s, err := completionScript(args[0])
	if err != nil {
		return err
	}
	fmt.Print(s)
	return nil
}
