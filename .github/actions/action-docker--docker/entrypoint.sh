test "$1" = "$INPUT_WHO"
test "$GITHUB_ACTIONS" = true
test -n "$GITHUB_OUTPUT"
echo "said=hello $1" >> "$GITHUB_OUTPUT"
