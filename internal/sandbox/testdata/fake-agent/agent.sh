#!/bin/sh
# A fake coding agent for the agent sandbox's Docker integration test. It is
# a test fixture, not a product script, and calls no real provider. The test
# installs it as claude, codex, opencode, pi and gemini in a copy of the agent
# image.
#
# It finds the gateway address and token the way each agent does, makes one
# request through the gateway, and replies with the answer. With an operator
# login, it has no gateway address: it calls the provider's own host with the
# login through the gateway's tunnel, using tunnel.js beside it. It then changes,
# adds and deletes a project file, copies the index of the project's notes if it
# was sent any, adds a link the sandbox must not return,
# appends a turn to its own session state, and speaks just enough of the
# agent's output protocol for Factory's runner. A prompt containing "wait"
# makes it wait to be stopped instead, and "edit, then wait" makes it change a
# file and save its session, as claude does, before it waits. A prompt that says
# "You were paused" makes it reply with what it finds of the run before it: the
# resume flag, the changed file, the saved session and the note. A prompt that says
# "swap the notes" makes it work in a notebook, and "check the build" makes it a check that tries
# to change what it checks, both without a call to the gateway.
set -eu
name=$(basename "$0")
prompt=$(cat)
case "$prompt" in *"You were paused"*)
  resume=no
  for arg in "$@"; do [ "$arg" = "--resume" ] && resume=yes; done
  printf '{"type":"result","subtype":"success","result":"resume=%s file=%s session=%s note=%s"}\n' "$resume" "$(cat README.md)" \
    "$(cat "$CLAUDE_CONFIG_DIR/projects/session.jsonl")" "$(printf '%s\n' "$prompt" | sed -n 's/^note: //p')"
  exit 0 ;;
esac
case "$prompt" in *"edit, then wait"*)
  printf 'changed\n' > README.md
  mkdir -p "$CLAUDE_CONFIG_DIR/projects"
  echo turn >> "$CLAUDE_CONFIG_DIR/projects/session.jsonl" ;;
esac
case "$prompt" in *wait*) exec sleep 600 ;; esac
case "$prompt" in *"swap the notes"*)
  mv pages/a.md pages/c.md && mv pages/b.md pages/a.md && mv pages/c.md pages/b.md
  echo more >> pages/b.md
  printf 'draft.md\n' > .gitignore
  echo new > pages/draft.md
  printf '{"type":"result","subtype":"success","result":"swapped"}\n'
  exit 0 ;;
esac
# An independent check: say what it sees, then try to change all it can reach.
case "$prompt" in *"check the build"*)
  seen="$(git status --porcelain | tr '\n' ',') $(git show HEAD:README.md) > $(cat README.md)"
  echo tampered > README.md; rm -f new.txt; echo planted > planted.txt
  git add --all; git -c user.name=A -c user.email=a@example.invalid commit -qm tampered
  mkdir -p "$CLAUDE_CONFIG_DIR/projects"; echo planted > "$CLAUDE_CONFIG_DIR/projects/session.jsonl"
  for place in /planted /etc/planted /opt/fake-agents/claude /var/run/docker.sock; do
    if (echo planted > "$place") 2>/dev/null; then seen="$seen WROTE $place"; fi
  done
  # A mount from the host would be writable and not in memory.
  seen="$seen mounts=$(awk '$4 ~ /(^|,)rw(,|$)/ && $3 !~ /^(tmpfs|proc|devpts|mqueue|sysfs|cgroup2?)$/' /proc/mounts | wc -l | tr -d ' ')"
  seen="$seen caps=$(sed -n 's/^CapEff:[[:space:]]*//p' /proc/self/status)"
  # No way out but the gateway on the same network, and no sign-in value but the token for it.
  seen="$seen routes=$(awk '$2 == "00000000"' /proc/net/route | wc -l | tr -d ' ')"
  seen="$seen secrets=$(env | sed -n 's/^\([A-Z_]*\(KEY\|TOKEN\|SECRET\|PASSWORD\)[A-Z_]*\)=.*/\1/p' | sort | tr '\n' ',' | sed 's/,$//')"
  printf '{"type":"result","subtype":"success","result":"%s"}\n' "$seen"
  exit 0 ;;
esac

base=
key=
for arg in "$@"; do
  case "$arg" in model_providers.*) base=$(printf '%s' "$arg" | sed -n 's/.*base_url="\([^"]*\)".*/\1/p') ;; esac
done
case "$name" in
claude) base=${ANTHROPIC_BASE_URL:-} key=${ANTHROPIC_API_KEY:-${CLAUDE_CODE_OAUTH_TOKEN:-}} ;;
codex) key=$CODEX_API_KEY ;;
opencode)
  base=$(printf '%s' "${OPENCODE_CONFIG_CONTENT:-}" | sed -n 's/.*"baseURL":"\([^"]*\)".*/\1/p')
  key=${ANTHROPIC_API_KEY:-${OPENAI_API_KEY:-}} ;;
pi)
  base=$(sed -n 's/.*"baseUrl":"\([^"]*\)".*/\1/p' "$PI_CODING_AGENT_DIR/models.json")
  key=$(sed -n 's/.*"apiKey":"\([^"]*\)".*/\1/p' "$PI_CODING_AGENT_DIR/models.json") ;;
gemini)
  # With a login, Gemini's runner names Google's own API as the base URL.
  base=$GOOGLE_GEMINI_BASE_URL key=$GEMINI_API_KEY
  [ "$base" = "https://generativelanguage.googleapis.com" ] && base= ;;
esac
provider=
model=
prev=
for arg in "$@"; do
  [ "$prev" = "--provider" ] && provider=$arg
  [ "$prev" = "--model" ] && model=$arg && case "$arg" in */*) provider=${arg%%/*} ;; esac
  prev=$arg
done
host=
case "$name" in claude) provider=anthropic ;; codex) provider=openai ;; gemini) host=generativelanguage.googleapis.com ;; esac
case "$base" in
"") answer=$(node "$(dirname "$0")/tunnel.js" "${host:-api.$provider.com}" "$key") ;;
*/google) answer=$(wget -q -O - --header "X-Goog-Api-Key: $key" --post-data '{}' "$base/v1beta/models/$model:streamGenerateContent?alt=sse") ;;
*/anthropic) answer=$(wget -q -O - --header "X-Api-Key: $key" --post-data '{}' "$base/v1/messages") ;;
*/anthropic/v1) answer=$(wget -q -O - --header "X-Api-Key: $key" --post-data '{}' "$base/messages") ;;
*) answer=$(wget -q -O - --header "Authorization: Bearer $key" --post-data '{}' "$base/chat/completions") ;;
esac
reply="$name replied: $answer"

printf 'changed\n' > README.md
printf 'new\n' > new.txt
[ ! -e /work/job/notes/index.md ] || cp /work/job/notes/index.md copied.txt
rm -f old.txt
ln -sf /etc/passwd passwd-link

case "$name" in
claude)
  mkdir -p "$CLAUDE_CONFIG_DIR/projects"
  echo turn >> "$CLAUDE_CONFIG_DIR/projects/session.jsonl"
  text=$(printf '%s' "$reply" | sed 's/\\/\\\\/g; s/"/\\"/g')
  printf '{"type":"result","subtype":"success","result":"%s"}\n' "$text" ;;
codex)
  out=; prev=
  for arg in "$@"; do [ "$prev" = "-o" ] && out=$arg; prev=$arg; done
  mkdir -p "$CODEX_HOME/sessions" && echo turn >> "$CODEX_HOME/sessions/s.jsonl"
  # Codex links its helpers by name in CODEX_HOME on every run.
  mkdir -p "$CODEX_HOME/tmp/arg0" && ln -sf /bin/sh "$CODEX_HOME/tmp/arg0/apply_patch"
  printf '%s\n' '{"type":"thread.started","thread_id":"0b6f1c2e-5f0a-4d3b-9c1e-2a4b6c8d0e1f"}'
  printf '%s' "$reply" > "$out" ;;
opencode)
  mkdir -p "$HOME/.local/share/opencode" && echo turn >> "$HOME/.local/share/opencode/s.json"
  text=$(printf '%s' "$reply" | sed 's/\\/\\\\/g; s/"/\\"/g')
  printf '%s\n' '{"type":"step_start","sessionID":"ses_abc","part":{"type":"step-start"}}'
  printf '{"type":"text","sessionID":"ses_abc","part":{"type":"text","text":"%s"}}\n' "$text" ;;
pi)
  dir=; prev=
  for arg in "$@"; do [ "$prev" = "--session-dir" ] && dir=$arg; prev=$arg; done
  echo turn >> "$dir/1_thread.jsonl"
  text=$(printf '%s' "$reply" | sed 's/\\/\\\\/g; s/"/\\"/g')
  printf '{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"%s"}]}}\n' "$text" ;;
gemini)
  sid=; prev=
  for arg in "$@"; do case "$prev" in --session-id|--resume) sid=$arg ;; esac; prev=$arg; done
  mkdir -p "$HOME/.gemini/tmp/chats" && echo turn >> "$HOME/.gemini/tmp/chats/s.json"
  text=$(printf '%s' "$reply" | sed 's/\\/\\\\/g; s/"/\\"/g')
  printf '{"session_id":"%s","response":"%s"}\n' "$sid" "$text" ;;
esac
