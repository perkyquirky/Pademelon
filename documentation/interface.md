# Interface: languages, accessibility and themes

This page covers the page itself: the settings dialog, the languages, the accessibility features, the themes and the mobile layout.

## The settings dialog

The **settings** button in the header opens these settings. The browser keeps each one, so each browser has its own settings.

| Setting | What it does |
|---|---|
| Language | The language of the page. |
| Theme | The colour theme. |
| Image dataset location | The dataset for ISOs and disk images. Refer to [images.md](images.md#the-image-location). |
| Zvol parent dataset | The dataset for the disks of new VMs. Refer to [vm-creation.md](vm-creation.md#before-you-start). |

The two dataset settings show only after you log in. They do not show while Pademelon is locked.

## Languages

The page is in 13 languages:

| Code | Language |
|---|---|
| `en` | English |
| `es` | Español |
| `fr` | Français |
| `de` | Deutsch |
| `pt-BR` | Português (Brasil) |
| `it` | Italiano |
| `ru` | Русский |
| `pl` | Polski |
| `hi` | हिन्दी |
| `zh-Hans` | 简体中文 |
| `ja` | 日本語 |
| `ko` | 한국어 |
| `ar` | العربية |

The server chooses the language in this order:

1. The `pademelon_lang` cookie, which the language picker in settings sets.
2. The `Accept-Language` header of the browser.
3. English.

Arabic shows from right to left. Dates, times and numbers use the format of the chosen language. A text that a translation does not have shows in English. Pademelon translates its own server messages. Error messages from TrueNAS and from libvirt stay in English.

The translations other than English are machine drafts. A native speaker must review each one. To correct a translation or add a language, refer to [the translation guide](../internal/web/i18n/README.md).

## Accessibility

The page follows the checklist of the A11Y Project. Tests in `internal/web/a11y_test.go` keep these features in place:

- A **skip to virtual machines** link is the first item for the keyboard.
- Each dialog has a name, and each button and field has a label for screen readers.
- The focus outline always shows.
- Text sizes scale with the font size of the browser.
- Each help hint is a ⓘ button. Tap or press it to show the hint. A hint does not need a mouse hover.
- The page uses no animation when the system asks for reduced motion.
- The page works in Windows high-contrast mode (forced colours).
- Job steps tell their state in text, not only by colour.

A screen reader cannot read the VM console, because it is a picture of the screen.

## Themes

The page has 15 colour themes:

| Light | Dark |
|---|---|
| bento | indigo night (the default) |
| melon | violet dusk |
| catppuccin latte | catppuccin mocha |
| lotus garden | dracula |
| ink wash | cinder rose |
| cotton candy skies | deep forest night |
| sharp edge | shadowed copper |
| tropical punch | |

The `-theme` flag sets the default for all browsers. A theme that you choose in settings wins in that browser. The page applies the theme before it shows, so it does not flash.

Each theme is a block of CSS colour values. A test checks that each pair of text and background colours has a contrast of at least 4.5:1 (WCAG AA). To add a theme, add its name to `internal/web/theme.go`, to the theme picker, and a CSS block in `index.html`. The tests then tell you if a name is missing or a colour is too faint.

Some themes have an accent that is too faint for text on their cards. Such a theme also sets `--accent-ink`. The page uses it for accent text and for the focus outline.

## Mobile layout

On a narrow screen, the page shows the VM list as a scrolling area with about three VM boxes, so the header and the panel stay in reach. The dialogs use the full width, and long names wrap.
