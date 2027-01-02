# Lists who uses each function and type that a diff changes. Input: graphify's graph.json. $diff: `git diff -U0`.
def line: (.source_location // "L0")[1:] | tonumber? // 0;
def is_test: test("(_test\\.go|\\.(spec|test|steps)\\.tsx?)$|(^|/)(e2e|testdata)/");
def folder: .source_file | if contains("/") then split("/")[:-1] | join("/") else "." end;
def place: "\(.label)  \(.source_file):\(line)";
def few($max): if length > $max then .[:$max] + ["and \(length - $max) more"] else . end;
def by(f): group_by(f) | map({key: (.[0] | f), value: .}) | from_entries;

(reduce ($diff | split("\n")[]) as $row ({file: null, ranges: []};
  if $row | startswith("+++ ") then .file = ($row[4:] | ltrimstr("b/"))
  elif $row | startswith("@@ ") then
    ($row | capture("\\+(?<start>\\d+)(,(?<count>\\d+))?")) as $at
    | ($at.start | tonumber) as $start
    | .ranges += [{file: (.file // ""), start: $start, end: ($start + ([($at.count // "1" | tonumber), 1] | max) - 1)}]
  else . end) | .ranges | by(.file)) as $ranges
| (.nodes | map({key: .id, value: .}) | from_entries) as $nodes
| ([.links[]
    | select(.relation | IN("calls", "indirect_call", "references", "uses", "implements", "embeds", "inherits", "extends", "dispatches_to"))
    | select(.source != .target)] | by(.target) | map_values(map(.source) | unique)) as $users
| def users: [$users[.id][]? | $nodes[.] | select(.source_file)];
  def in_code: map(select(.source_file | is_test | not));
  [.nodes[] | select($ranges[.source_file // ""] and line > 0 and (.source_file | is_test | not))]
| group_by(.source_file)
| map(sort_by(line) | . as $inside | $ranges[.[0].source_file] as $changed
    | range(length) as $i | $inside[$i] | line as $start
    | (first($inside[$i + 1:][] | line | select(. > $start)) // infinite) as $next
    | select(any($changed[]; .start < $next and .end >= $start)))
| map(select(.label != (.source_file | split("/") | last)))
| map(. as $node | users as $all | ($all | in_code) as $near | ($near | map(.id)) as $known
    | ([$near[] | users[]] | in_code | unique_by(.id) | map(select(.id | . != $node.id and (IN($known[]) | not)))) as $far
    | {place: place, near: ($near | map(place)), far: ($far | by(folder) | to_entries | map("\(.key) \(.value | length)")),
       tests: (($all | length) - ($near | length)), size: (($near | length) + ($far | length))})
| sort_by(-.size)
| if length == 0 then "No changed function or type found in the map." else
    .[] | .place,
      (if .near == [] then "  no user in the map: search the text" else (.near | few(12)[] | "  " + .) end),
      (if .far == [] then empty else "  one step further: " + (.far | few(8) | join(", ")) end),
      (if .tests == 0 then empty else "  tests: \(.tests)" end)
  end
