# tm in Termux

Android's keyboards make `Ctrl-\`, the key that opens tm's menu, tedious to type. There are two ways
around it.

## Without any setup

Press `Ctrl-4`: tap `CTRL` in the row of extra keys above the keyboard, then type `4`. Termux sends
the same byte for it as for `Ctrl-\`.

## With a key of its own

Termux lets you choose its extra keys. [termux.properties](termux.properties) is an example with a
key for tm:

|     |      |     |     |     |     |      |
| --- | ---- | --- | --- | --- | --- | ---- |
| ESC | /    | -   | tm  | ↑   | fzf | PGUP |
| TAB | CTRL | ALT | ←   | ↓   | →   | PGDN |

- `tm` sends `Ctrl-\`. The menu opens on the session you used last, so `tm` then Enter goes back and
  forth between two sessions.
- `fzf` sends `Ctrl-R`, which searches the shell's history, with [fzf](https://github.com/junegunn/fzf)
  when its key bindings are set up in your shell.
- Swipe up on a key for its second one: `\` on `/`, `|` on `-`, Home on `←`, End on `→`.

To use it, copy the `extra-keys` setting into `~/.termux/termux.properties`, in place of the one
there if you have set it, then run:

```bash
termux-reload-settings
```

Don't add `ENTER` to the `tm` key's macro to switch with one tap: tm drops what arrives together
with `Ctrl-\`, so the menu would open and wait.
