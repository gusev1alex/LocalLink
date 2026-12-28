# Interface · Option 09

LocalLink 0.11.14 draws the main surfaces using the same native Go renderer in SwiftUI/AppKit and Win32. The 1100 × 687.5 design grid, card positions, eight-tooth gear, shadow offsets, glass gradients and six palettes follow the supplied Option 09 canvas. The renderer embeds PT Serif. Font rasterization, corner clipping and shadow falloff can differ from the reference.

These are images from the shared drawing code using demonstration data. They show no real peer, file, game or credentials. The example desktop under the session menu is synthetic. The host manages access to Windows. The Mac client opens a viewing session. Secondary forms and platform permission prompts use native controls.

## Light monochrome

| Computers | Files | Drop target |
| --- | --- | --- |
| ![Computers · Light monochrome](../assets/screens/connections-0.png) | ![Files · Light monochrome](../assets/screens/files-0.png) | ![Drop target · Light monochrome](../assets/screens/drop-0.png) |

| Settings | Connection | Session menu |
| --- | --- | --- |
| ![Settings · Light monochrome](../assets/screens/settings-0.png) | ![Connection · Light monochrome](../assets/screens/connect-0.png) | ![Session menu · Light monochrome](../assets/screens/session-0.png) |

## Dark monochrome

| Computers | Files | Drop target |
| --- | --- | --- |
| ![Computers · Dark monochrome](../assets/screens/connections-1.png) | ![Files · Dark monochrome](../assets/screens/files-1.png) | ![Drop target · Dark monochrome](../assets/screens/drop-1.png) |

| Settings | Connection | Session menu |
| --- | --- | --- |
| ![Settings · Dark monochrome](../assets/screens/settings-1.png) | ![Connection · Dark monochrome](../assets/screens/connect-1.png) | ![Session menu · Dark monochrome](../assets/screens/session-1.png) |

## Light blue

| Computers | Files | Drop target |
| --- | --- | --- |
| ![Computers · Light blue](../assets/screens/connections-2.png) | ![Files · Light blue](../assets/screens/files-2.png) | ![Drop target · Light blue](../assets/screens/drop-2.png) |

| Settings | Connection | Session menu |
| --- | --- | --- |
| ![Settings · Light blue](../assets/screens/settings-2.png) | ![Connection · Light blue](../assets/screens/connect-2.png) | ![Session menu · Light blue](../assets/screens/session-2.png) |

## Dark blue

| Computers | Files | Drop target |
| --- | --- | --- |
| ![Computers · Dark blue](../assets/screens/connections-3.png) | ![Files · Dark blue](../assets/screens/files-3.png) | ![Drop target · Dark blue](../assets/screens/drop-3.png) |

| Settings | Connection | Session menu |
| --- | --- | --- |
| ![Settings · Dark blue](../assets/screens/settings-3.png) | ![Connection · Dark blue](../assets/screens/connect-3.png) | ![Session menu · Dark blue](../assets/screens/session-3.png) |

## Light multicolor

| Computers | Files | Drop target |
| --- | --- | --- |
| ![Computers · Light multicolor](../assets/screens/connections-4.png) | ![Files · Light multicolor](../assets/screens/files-4.png) | ![Drop target · Light multicolor](../assets/screens/drop-4.png) |

| Settings | Connection | Session menu |
| --- | --- | --- |
| ![Settings · Light multicolor](../assets/screens/settings-4.png) | ![Connection · Light multicolor](../assets/screens/connect-4.png) | ![Session menu · Light multicolor](../assets/screens/session-4.png) |

## Dark multicolor

| Computers | Files | Drop target |
| --- | --- | --- |
| ![Computers · Dark multicolor](../assets/screens/connections-5.png) | ![Files · Dark multicolor](../assets/screens/files-5.png) | ![Drop target · Dark multicolor](../assets/screens/drop-5.png) |

| Settings | Connection | Session menu |
| --- | --- | --- |
| ![Settings · Dark multicolor](../assets/screens/settings-5.png) | ![Connection · Dark multicolor](../assets/screens/connect-5.png) | ![Session menu · Dark multicolor](../assets/screens/session-5.png) |

## Verification

Run `go run ./cmd/artwork` to reproduce the previews and `go test ./internal/canvas` to verify layout bounds, control identities, offline restrictions and the principal actions across six rendering scales. On Apple Silicon, `bash scripts/probe-canvas.sh` runs the production Swift CGImage bridge and Win32 pre-blit DIB conversion on identical synthetic states. It compares all four pixel channels and control metadata for 36 combinations and also emits host-specific previews. The session page is a Mac client overlay. Its Windows buffer is a parity test only. The public session previews include a synthetic desktop for context.

The compact panel keeps text and icons opaque over adjustable glass. The second display and primary button have separate hit areas. For more than two outputs, use the next-display action. The four color controls show fixed choices on both platforms. Monochrome disables accent changes. The drag target adds files to the queue and sending requires a separate action.

A render fixture cannot verify platform integration. Windows was cross-compiled. Its physical tray, drag-and-drop and DPI behavior still need a Windows session.
