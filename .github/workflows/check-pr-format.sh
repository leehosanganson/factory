#!/usr/bin/env bash
# Checks a pull request title and description against the rules in CONTRIBUTING.md.
# Inputs come from the environment so the text is never interpreted by the shell.
set -euo pipefail

: "${PR_TITLE?PR_TITLE is required}"
: "${PR_BODY?PR_BODY is required}"
: "${PR_NUMBER:?PR_NUMBER is required}"
PR_AUTHOR=${PR_AUTHOR:-}
# The changed files of the web app's screens, one per line. Empty when unknown.
export PR_SCREENS=${PR_SCREENS:-}

types='feat|fix|docs|refactor|perf|build|ci|chore|style|revert'
problems=()

if [[ $PR_AUTHOR == 'dependabot[bot]' ]]; then
  # Dependabot writes its own description and cannot know the number; its title still names a type and slice.
  if ! [[ $PR_TITLE =~ ^($types)\([a-z0-9][a-z0-9._/-]*\):\ .+ ]]; then
    problems+=("The title must look like 'build(deps): bump example from 1.0 to 1.1'.")
  fi
else
  if ! [[ $PR_TITLE =~ ^($types)\([a-z0-9][a-z0-9._/-]*\)!?:\ [^[:space:]].*\ \#$PR_NUMBER$ ]]; then
    problems+=("The title must be 'type(slice): description #$PR_NUMBER', with type one of ${types//|/, } (not test), a lower-case slice, and this pull request's number at the end.")
  fi
  # Read untrusted Markdown as data, including on edits and forks.
  if ! errors=$(python3 - <<'PY'
import os
import re

code = r'^[ \t]*(`{3,}|~{3,})[^\n`]*\n.*?^[ \t]*\2[`~]*[ \t]*$|(?<!`)(`+)(?!`)[^\n]+?(?<!`)\3(?!`)'
# A comment sign inside code is text.
body = re.sub('(' + code + r')|<!--.*?(?:-->|\Z)', lambda m: m[1] or '', os.environ['PR_BODY'].replace('\r', ''), flags=re.S | re.M)
# GitHub reads no issue numbers or closing words in code.
prose = re.sub('(' + code + ')', ' ', body, flags=re.S | re.M)
sections = {}
active = {}
fence = ''
for line in body.splitlines():
    if fence:
        if re.fullmatch(r'\s*' + fence + fence[0] + r'*\s*', line):
            fence = ''
        continue
    block = re.match(r'\s*(`{3,}|~{3,})[^`]*$', line)
    if block:
        fence = block[1]
        continue
    heading = re.fullmatch(r'(#{1,6})\s+(.+?)\s*', line)
    if heading:
        level = len(heading[1])
        active = {k: v for k, v in active.items() if k < level}
        active[level] = sections.setdefault(heading[2].lower(), [])
        line = ''
    for lines in active.values():
        lines.append(line.strip())

errors = []
for name in ['What changed', 'Why', 'GitHub Issue', 'How to verify', 'End-to-end test evidence']:
    if name.lower() not in sections:
        errors.append(f"The description needs a '## {name}' section.")

proof = sections.get('end-to-end test evidence', [])
media = r'!\[[^]]*\]\([^)]+\)|<(img|video)\s|https://github\.com/user-attachments/assets/|https://\S+\.(png|jpe?g|gif|webp|mp4|webm|mov)|\[[^]]*(video|recording|film|clip|demo|walkthrough|screencast|screenshot|picture)[^]]*\]\(https://[^)]+\)'
if not re.search(media + r'|^([-*]\s+)?No picture:\s*[^\s<]', '\n'.join(proof), re.I | re.M):
    errors.append("'End-to-end test evidence' needs a screenshot, short video or 'No picture: <reason>'.")

def cells(line):
    return [c.strip().lower() for c in re.split(r'(?<!\\)\|', line.removeprefix('|').removesuffix('|'))]

def empty(value):
    if re.search(media, value, re.I):
        return False
    value = re.sub(r'<[^>]*>|&nbsp;', '', value).strip(' \t.*_~-–—`').lower()
    return value in ('', 'works', 'tests pass', 'all tests passed', 'n/a', 'tbd')

issue = r'(?:(?<!&)#\d+\b|\bGH-\d+\b|https?://github\.com/[^/\s]+/[^/\s]+/issues/\d+\b)'
closing = re.search(r'\b(?:close[sd]?|fix(?:es|ed)?|resolve[sd]?):?\s+(?:[\w.-]+/[\w.-]+)?' + issue, prose, re.I)
named = '\n'.join(sections.get('github issue', []))
if not any(not empty(line) for line in sections.get('github issue', [])):
    errors.append('Name the GitHub issue or explain why there is none.')
if not any(not empty(line) for line in sections.get('what changed', [])):
    errors.append('List the promises under What changed.')
if closing or re.search(issue, named, re.I):
    columns = ['requirement', 'how it was tried', 'what was seen', 'result', 'test that keeps it true']
    table = False
    row = 0
    for i, line in enumerate(proof):
        if cells(line) == columns and i+1 < len(proof):
            rule = cells(proof[i+1])
            table = len(rule) == len(columns) and all(re.fullmatch(':?-+:?', c) for c in rule)
            continue
        if not table or not line or '|' not in line:
            table = False
            continue
        if i and cells(proof[i-1]) == columns:
            continue
        row += 1
        values = cells(line)
        if len(values) != len(columns):
            errors.append(f'Row {row} needs five cells. Escape pipes with \\|.')
            continue
        result = re.sub(r'[^a-z]+', ' ', re.sub(r'<[^>]*>|&nbsp;', ' ', values[3])).strip()
        if result not in ('done', 'not done', 'not checked', 'not in this pull request'):
            errors.append(f'Row {row} needs Done, Not done, Not checked or Not in this pull request as its Result.')
        if closing and result != 'done':
            errors.append(f'Cannot close the issue. Row {row} is {result or "missing a result"}.')
        for j in ([0, 1, 2, 4] if result == 'done' else [0]):
            if empty(values[j]):
                errors.append(f'Row {row} needs {columns[j].capitalize()}.')
    if not row:
        errors.append('End-to-end test evidence needs the requirement table from the template and at least one row.')

# A new or changed screen is compared with its agreed design, state by state.
if os.environ.get('PR_SCREENS', '').strip() and re.match(r'(feat|fix|style)\b', os.environ['PR_TITLE']):
    design = sections.get('design compared', [])
    exception = any((m := re.match(r'(?:[-*]\s+)?No design:(.*)', line, re.I)) and not empty(m[1]) for line in design)
    kinds = r'\.(?:png|jpe?g|gif|webp)\b'
    attached = r'https://github\.com/user-attachments/assets/[\w-]+'
    picture = r'https://\S+' + kinds + '|' + attached
    fixed = r'https://\S+/[0-9a-f]{40}/\S+' + kinds + '|' + attached
    columns = ['screen and state', 'agreed', 'built', 'what differs and why']
    table = False
    row = 0
    for i, line in enumerate(design):
        if cells(line) == columns and i+1 < len(design):
            rule = cells(design[i+1])
            table = len(rule) == len(columns) and all(re.fullmatch(':?-+:?', c) for c in rule)
            if not table:
                errors.append("A table in '## Design compared' needs '| --- | --- | --- | --- |' below its heading.")
            continue
        if not table or '|' not in line:
            table = False
            continue
        if cells(design[i-1]) == columns:
            continue
        row += 1
        values = cells(line)
        if len(values) != len(columns):
            errors.append(f'Design row {row} needs four cells. Escape pipes with \\|.')
            continue
        if not re.search(fixed, values[1]):
            errors.append(f'Design row {row} needs the agreed picture, linked by its commit.')
        if not re.search(picture, values[2]):
            errors.append(f'Design row {row} needs a picture of the built screen.')
        if empty(values[0]) or empty(values[3]):
            errors.append(f"Design row {row} needs its state, and each difference with its reason or 'none'.")
    if exception and row:
        errors.append("'## Design compared' has a table and 'No design'. Keep one of them.")
    if not exception and not row:
        errors.append("This changes a screen. '## Design compared' needs the table from the template, or 'No design: <reason>'.")
    if row and not re.search(r'^(?:[-*]\s+)?Design check:.*https://github\.com/\S+/(?:issues|pull)/\d+#issuecomment-\d+', '\n'.join(design), re.I | re.M):
        errors.append("'## Design compared' needs 'Design check: <link to the comment>'.")
for error in errors:
    print(error)
PY
  ); then
    problems+=("Could not check the description.")
  elif [[ -n $errors ]]; then
    problems+=("$errors")
  fi
fi

if ((${#problems[@]})); then
  printf 'Pull request format does not follow CONTRIBUTING.md:\n' >&2
  printf -- '- %s\n' "${problems[@]}" >&2
  exit 1
fi
echo 'Pull request title and description follow CONTRIBUTING.md.'
