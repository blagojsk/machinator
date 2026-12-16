# internal/qr test data

Module matrices made once by a reference encoder, never at test time.

- Reference encoder: `qrencode` (libqrencode), Homebrew, version 4.1.1 (recorded in `REFERENCE`, written by
  `gen.sh`). It is not a dependency of the module.
- `cases.tsv`: name, minimum version, input (tab separated). `gen.sh` turns each into `<name>.txt`, one line per
  row, `#` dark and `.` light, no quiet zone, with
  `qrencode -t ASCII -l M -8 -m 0 [-v N] -- <input>`: level M, byte mode, no margin, and the version forced
  when the second column is not 0.
- `v1-*`, `v4-*`, `v7-*`, `v10-*` are forced to that version. `auto-*` leave version and mask to qrencode. Every
  case uses the mask qrencode chose.
- qrencode's command line cannot force a mask (libqrencode exposes that in its API only). So the eight mask
  conditions are checked against the ISO/IEC 18004 table 10 formulas in `TestMasks`, and the cases are chosen
  (`v1-mask5`, `v4-mask5` for the one the others miss) so that qrencode's own choice covers all eight masks, which
  `TestAgainstReference` asserts.
- The penalty rules follow qrencode's reading of rule 3 (run lengths in the ratio 1:1:3:1:1, the edge of the
  symbol counting as light), because the mask it picks has to match module for module.

Regenerate: `cd internal/qr/testdata && sh gen.sh`.
