# Console

The **vnc** button in a VM panel shows how to reach the screen of the VM. For a VNC display, it also opens a console in a browser tab, through Pademelon. You do not need access to the TrueNAS web UI. The console needs tier 3. With a token, it also needs the login, because the console details include the console password. Refer to [access.md](access.md#tiers).

## The console details

The dialog lists each display device of the VM, with its protocol (VNC or SPICE), port and password. A link opens the console in a client on your computer, for example a VNC viewer.

- The port listens only while the VM runs.
- A display with an automatic port has no fixed address. TrueNAS picks the port when the VM starts. Set a fixed port on the display device to get a link.
- A display that you added to a running VM works after the next start.

## The browser console

**open in a browser tab** opens the noVNC console in a new tab. noVNC is a VNC client in JavaScript, and it is part of Pademelon.

TrueNAS 25.10 has a web display (websockify) only for SPICE devices, and refuses web access on a VNC device. noVNC needs a websocket that carries the VNC stream. Thus Pademelon gives that websocket itself and sends the bytes to the VNC port of the VM. The target always comes from the data of the poller, never from the request, so the route is not an open proxy.

The browser console needs a VNC display with a fixed port. Pademelon allows 8 console connections at the same time.

If the connection drops, the console connects again by itself. It tries 6 times, after 1s, 2s, 4s, 8s, 15s and 15s. The status line shows each try. The console stops the tries if the VM stops, or if the VNC login fails.

### Compression

The **compression** select in the console tab sets how much QEMU compresses the screen of the VM. The browser keeps your choice for each VM. A change takes effect at once. Click the **i** button next to the select to see a short help.

QEMU compresses the screen with the CPU of the VM host. A higher level uses more CPU on the host and sends less data on the network.

| Level | CPU load on the VM host | Network traffic | Use it for |
|---|---|---|---|
| 0 | lowest (no compression) | most | A fast LAN and a busy host. |
| 2 | low | medium | The noVNC default. |
| 4, 6 | higher | less | A slower link. |
| 8 | highest | least | A slow link and a host with free CPU. |

The image quality is the same at each level. TrueNAS starts QEMU without the `lossy` option of the VNC display, so QEMU does not send JPEG. To see the options, run this command in the TrueNAS shell:

```shell
ps -eo args | grep '[q]emu' | grep -o '\-vnc [^ ]*'
```

If the console is slow, refer to [troubleshooting.md](troubleshooting.md#the-console-is-slow-or-freezes).

A screen reader cannot read the console. It is a picture of the screen of the VM.

## Type text into the VM

TrueNAS gives the VNC console no clipboard path to the guest. The **paste** button in the console tab sends text to the VM as key presses instead. Use it for a password or a command in an installer.

1. Click **paste**.
2. Set **guest keyboard layout** to the layout of the guest. The console has 23 layouts. The browser keeps your choice for each VM.
3. Paste or write the text.
4. Click **type into the VM**.

- The VM gets physical keys, and the keymap of the guest turns them into characters. Thus the console must know the layout of the guest, not the layout of your computer. If symbols come out wrong, choose the layout that the guest uses.
- The limit is 4000 characters. Use SSH for more text.
- The console tells you if the layout cannot type a character.
- Nothing copies back out of the VM. Use SSH for that.

### The layout tables

The layout tables come from xkeyboard-config, the source of the Linux desktop keymaps. The Linux text console keymaps follow it, but some of them do not have all AltGr characters. Thus the console types a character with a plain or Shift key when the layout has one, and uses AltGr only when it must. A dead key, for example `^` on a German keyboard, gets a Space after it, so the guest prints the character alone. If one character comes out wrong in a text console but the layout is correct, report the character and the layout.

To add a layout, add it to the `LAYOUTS` list in `scripts/gen-console-layouts.py`, then run the script. The script needs Python 3 and libxkbcommon.
