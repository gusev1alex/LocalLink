# Interface · Option 09

Actual macOS 0.11.12 SwiftUI views rendered offscreen against demonstration data. All addresses are reserved for documentation. No real pair, credentials or user files were used.

| Monochrome | Light | Dark |
| --- | --- | --- |
| Pure neutral surfaces | ![Light monochrome](../assets/screens/connections-0.png) | ![Dark monochrome](../assets/screens/connections-1.png) |
| One accent | ![Light accent](../assets/screens/connections-2.png) | ![Dark accent](../assets/screens/connections-3.png) |
| Multiple semantic accents | ![Light multicolor](../assets/screens/connections-4.png) | ![Dark multicolor](../assets/screens/connections-5.png) |

| Files | Settings |
| --- | --- |
| ![Light files](../assets/screens/files-2.png) | ![Light settings](../assets/screens/settings-2.png) |
| ![Dark files](../assets/screens/files-3.png) | ![Dark settings](../assets/screens/settings-3.png) |

## Design review

| Requirement | 0.11.12 |
| --- | --- |
| Neutral light/dark, six themes | Confirmed in macOS fixture renders. Accent and connection state colors are distinct in multicolor mode. |
| Floating top tabs, no left rail or extra title row | Confirmed in macOS renders. Windows source has top tabs, but native title bar remains. |
| Equal-size device cards; disabled gray offline devices | Confirmed in macOS renders; offline button is inactive, though its text in dark mode is too faint. |
| PT Serif and rounded hollow 8-tooth gear | Mac renders show serif headings and smooth outline gear; PT Serif depends on font installation. Some supporting controls retain system text. |
| Soft shadows toward lower right, subtle static grain | Grain is visible in both themes and too pronounced on dark backgrounds; selected cards have soft shadows. The main cards are solid, not translucent matte glass. |
| Files as separate tab, drop state and motion | Separate file UI rendered. macOS source has the drop message and animated state. Drag interaction, Windows drop and motion need live verification. |
| Settings and session opacity | Appearance controls are visible on macOS; actual fullscreen overlay and Windows behavior not live-tested. |
| Layout | Mac screens generally follow the intended hierarchy. Some stock controls, unused space and unbalanced secondary pages still differ from the approved aesthetic. |

The initial visual direction is implemented, not a pixel-for-pixel reproduction of the original design SVG. Windows has been cross-compiled; its layout and interaction on physical hardware have not been visually confirmed.
