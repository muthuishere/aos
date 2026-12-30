// Get ready for a call: two apps side by side, sound on at a sane level.
// input: {"left": "Google Chrome", "right": "Notes", "monitor": 1, "volume": 40, "save": "/tmp/before.json"}
// Undo it afterwards with: aos window arrange <save>
import { sideBySide } from "aos:layout"
const { left, right, monitor = 1, volume = 40, save } = input
if (save) await ops["window-save"]({ args: [save] })
await Promise.all([left, right].map(app => ops["launch"]({ args: [app], "or-focus": true, wait: true })))
const placed = await sideBySide(left, right, monitor)
await ops["audio-mute"]({ args: ["off"] })
await ops["audio-volume"]({ args: [String(volume)] })
;({ placed, volume, saved: save || null })
