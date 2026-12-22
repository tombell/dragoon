__dragoon_query() {
    local dest
    dest=$(command dragoon query "$@") || return $?
    [[ -n $dest && $dest != *$'\n'* ]] || return 1
    builtin cd -- "$dest"
}

# Force relative paths to stay local even when CDPATH is set.
__dragoon_cd() {
    [[ -n $1 ]] || return 1
    if [[ $1 == /* ]]; then
        builtin cd -- "$1"
    else
        builtin cd -- "./$1"
    fi
}

__dragoon_jump() {
    if (( $# == 0 )); then
        builtin cd -- "$HOME"
    elif (( $# == 1 )) && [[ $1 == - ]]; then
        builtin cd -
    elif (( $# == 1 )) && [[ -d $1 ]]; then
        __dragoon_cd "$1"
    elif (( $# >= 2 )) && [[ ${@: -2:1} == -- ]]; then
        # Space-Tab appends -- PATH after the search terms.
        __dragoon_cd "${@: -1}"
    else
        __dragoon_query --exclude "$PWD" -- "$@"
    fi
}

__dragoon_pick() {
    __dragoon_query --interactive -- "$@"
}

__dragoon_subcommand() {
    case $1 in
        init|add|remove|query|edit|import|export|help|--help|-h|--version|-V) return 0 ;;
        *) return 1 ;;
    esac
}

function dragoon {
    if __dragoon_subcommand "${1-}"; then
        command dragoon "$@"
    elif [[ ${1-} == -i || ${1-} == --interactive ]]; then
        shift
        __dragoon_pick "$@"
    else
        __dragoon_jump "$@"
    fi
}

__dragoon_available() {
    ! command -v "$1" >/dev/null 2>&1 && ! alias "$1" >/dev/null 2>&1
}

__dragoon_register dragoon
{{range .}}
if __dragoon_available {{.}}; then
    function {{.}} { __dragoon_jump "$@"; }
    __dragoon_register {{.}}
fi
if __dragoon_available {{.}}i; then
    function {{.}}i { __dragoon_pick "$@"; }
fi
{{end}}
