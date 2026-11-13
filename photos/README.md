# photos

Camera cards go to the NAS by themselves, and darktable works on a month at a time pulled back from it.

| File | |
|---|---|
| `photo-card` | udiskie's event hook: hands any mount with a `DCIM` folder to `photo-import` |
| `photo-import` | copies a card's new photos to the NAS by month through photofs, refusing on name clashes, then ejects the card; logs to `~/.local/state/photo-import.log` |
| `photo-month` | `get`/`clear` a month of darktable working copies, `push` exports, `backup` darktable's databases and sidecars, list `months` |
| `config.example` | the NAS address and paths; copy to `config` (gitignored) |
| `niri.kdl` | starts udiskie and the 15-minute `photo-month backup` loop |

Needs udiskie with the dotfiles' `udiskie` config, `photofs` on `PATH`, plan9port's `9pfuse`, key-based ssh to the NAS with rsync enabled there, and darktable set to write sidecars after edit.

## Install

```sh
../install
cp config.example config   # then fill it in
```

Then add to the end of the niri config:

```kdl
include "/home/ramb/src/scripts/photos/niri.kdl"
```
