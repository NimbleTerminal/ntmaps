---
title: "Embedding in a larger program"
weight: 70
---

# Embedding in a larger program

## Routing messages

A host with several components must still deliver the map's messages when the map is not focused.

| Function | Recognizes | Route to |
| --- | --- | --- |
| `ntmaps.IsMapUpdate(msg)` | map results, picture preparation and presentation messages, terminal discovery and geometry events | every picture owner on the terminal |
| `ntmaps.IsMapOwnMsg(msg)` | map inputs and the map's own draw and animation results | the map that produced or expects them |

```go
if ntmaps.IsMapUpdate(msg) {
    var cmd tea.Cmd
    m.mv, cmd = m.mv.Update(msg)
    return m, tea.Batch(cmd, m.otherPicture.Update(msg))
}
```

Run every command returned. Picture messages are filtered inside each owner by identity, so broadcasting them is safe. A host may instead forward every message to each picture owner and route navigation keys only to the focused one.

## Sharing a terminal

```go
session := ntpicture.NewTerminalSession(ntpicture.TerminalOptions{})
mv := ntmaps.NewWithConfig(ntmaps.Config{
    Session:     session,
    NextImageID: ntpicture.NextImageID,
    PreferKitty: true,
    KittyMedium: ntmaps.KittyMediumSharedMemory,
})
```

Pass the same `Session` and image ID allocator to every picture owner in the host. Without them the map makes its own session. A session you supply stays yours to close.

## Cleaning up

| When | Do |
| --- | --- |
| The map is removed, or the program quits | run `mv.Dispose()` while the event loop is alive, for example `tea.Sequence(mv.Dispose(), tea.Quit)` |
| After the program ends | `mv.Close()`, then close a shared session |
| Quitting on the main screen and keeping the last frame | put `mv.View().Content` in the final view with `AltScreen = false`, and run `tea.Sequence(mv.Keep(), tea.Quit)` |

`Close()` after `Keep()` preserves the frame. All three tolerate repeated calls.

## Mouse away from the origin

The map reads mouse events in its own cell coordinates. Translate them with `ntmaps.OffsetMouse(msg, x, y)` before forwarding, where `x`, `y` is the map's top-left cell. Keep routing motion to the map while `Dragging()` is true, so a drag that leaves the pane still ends properly.
