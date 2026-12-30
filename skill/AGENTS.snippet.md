## Code tours

This repository's guided tours live in `.tours/` and are walked with [Docent](https://github.com/primandproper/docent).

- To write or update a tour, run `docent guide` and follow it exactly.
- Check every anchor with `docent resolve <tour> --step <id>`.
- A tour isn't done until `docent validate --strict --json <tour>` prints no diagnostics.
- If your change touches code a tour points at, or makes a tour's narrative untrue, update the tour in the same change. Read each step `docent check` names before running `docent stamp --working-tree`: a new hash says the step is still right.
- `docent stale --json` lists tours the code has moved away from, with the diffs to work from.
