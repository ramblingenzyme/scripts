# photos

Camera cards go to the NAS by themselves, and darktable works on a month at a time pulled back from it.

| File | |
|---|---|
| `photo-card` | udiskie's event hook: hands any mount with a `DCIM` folder to `photo-import` |
| `photo-import` | copies a card's new photos to the NAS by month through photofs, refusing on name clashes, then ejects the card; logs to `~/.local/state/photo-import.log` |
| `photo-month` | `get`/`clear` a month of darktable working copies, `push` exports, `backup` darktable's databases and sidecars, list `months` |
| `install` | sets the darktable preferences `photo-month` relies on (export path, export overwrite, sidecars after edit), with darktable closed; run by the repo's `install` |
| `config.example` | the NAS address and paths; copy to `config` (gitignored) |
| `niri.kdl` | starts udiskie and the 15-minute `photo-month backup` loop |

Needs udiskie with the dotfiles' `udiskie` config, `photofs` on `PATH`, plan9port's `9pfuse`, key-based ssh to the NAS with rsync enabled there, and darktable's preferences as `install` sets them.

## Why it's set up this way

**Where things live on the NAS:**

| Path | Holds | Written by |
|---|---|---|
| `photos/raw/YYYY-MM`, `photos/jpg/YYYY-MM`, `photos/undated` | originals, never changed | `photo-import`, adding only |
| `photos/edits/YYYY-MM` | darktable exports | `photo-month push`, by hand; a re-export replaces its file |
| `homes/<user>/Backup/darktable` | `library.db`, `data.db`, and sidecars as `xmp/YYYY-MM` | `photo-month backup`, every 15 min |

The databases are in the home share because they change constantly, and `photos` has WriteOnce (with Auto Lock off; see the dotfiles README). Hyper Backup covers both.

**Edits are kept twice.** darktable keeps them in `library.db`, keyed by each photo's path, and in a sidecar per edited photo (`write_sidecar_files=after edit`). Each covers what the other can't:
- Removing a photo from darktable deletes its edits from the library; its sidecar survives, and comes back with the next `get`.
- The library also holds film rolls, and possibly ratings on photos never edited, since `after edit` only writes a sidecar once a photo is edited; `data.db` holds styles and presets, which nothing else does.

**Leave a month's film roll in darktable after `clear`.** Its photos show as missing until the next `get` puts them back at the same path, and then they pick their edits up again. Removing it loses what only the library holds; edited photos come back from their sidecars when the folder is imported again. The film rolls still pointing at `/mnt/storage/Photos` are the older copy: once a month is re-imported from the working folder and looks right, *remove* (not *delete*) its old film roll.

**`photo-import` refuses a card if any photo shares a name with a different one on the NAS.** Camera numbering wraps at 9999 and every Fuji body uses the same prefixes (`DSCF`, `_DSF`), and the import skips names already there, so without the check a new photo could be dropped silently. The fix is renaming by hand, then reinserting the card.

**`clear` deletes nothing unless every photo is on the NAS** at the same name and size, so it can't delete the only copy.

## Install

```sh
../install
cp config.example config   # then fill it in
```

Then add to the end of the niri config:

```kdl
include "/home/ramb/src/scripts/photos/niri.kdl"
```
