import TribrachData

/-!
Writes or checks every file under `stores/`. From the repository root:

* `lake exe stores` checks the committed files;
* `lake exe stores write` rewrites them.
-/

open Lean Tribrach TribrachData

def files : Except String (List (System.FilePath × Json)) := do
  return [
    ("stores/postgres/dialect.json", Postgres.dialect.toJson),
    ("stores/postgres/plans/tables.json", (← Postgres.tables).toJson)]

def main (args : List String) : IO UInt32 := do
  let fs ← match files with
    | .ok fs => pure fs
    | .error e => IO.eprintln s!"error: {e}"; return 1
  let mut stale := false
  for (path, j) in fs do
    let text := j.pretty ++ "\n"
    if args == ["write"] then
      if let some dir := path.parent then IO.FS.createDirAll dir
      IO.FS.writeFile path text
      IO.println s!"wrote {path}"
    else if (← (some <$> IO.FS.readFile path).catchExceptions fun _ => pure none) == some text then
      IO.println s!"ok   {path}"
    else
      IO.eprintln s!"{path} is out of date; run `lake exe stores write`"
      stale := true
  return if stale then 1 else 0
