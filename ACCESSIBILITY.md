# Accessibility

This page tells which accessibility features Pademelon has, what the tests check, and what does not work yet.

Pademelon follows the checklist of [the A11Y Project](https://www.a11yproject.com/checklist/). The goal is WCAG 2.2 level AA. No person with assistive technology tested the page yet, so this is a goal, not a claim of conformance.

## Keyboard

- A **skip to virtual machines** link is the first item for the keyboard. It moves the focus to the VM list.
- The focus outline always shows. No CSS rule removes it.
- The dialogs are native `<dialog>` elements. The browser keeps the focus in an open dialog, and Escape closes it.
- Escape closes an open menu.
- Each help hint is a ⓘ button. Tap or press it to show the hint. A hint does not need a mouse hover.

## Screen readers

- Each dialog has a name. A screen reader reads the name when the dialog opens.
- Each button and field has a label.
- A live region tells you about changes, for example the result of an action.
- A help hint is linked to its field with `aria-describedby`, so a screen reader reads the hint with the field.
- A field with a bad value gets `aria-invalid`. Colour is not the only sign.
- The selected VM gets `aria-current`.
- Job steps tell their state in text, not only by colour.
- A hidden part of a dialog is `inert`, so the keyboard and the screen reader skip it.

## Display

- Text sizes are in `rem`. They scale with the font size of the browser.
- Each of the 15 themes has a contrast of at least 4.5:1 between text and background (WCAG AA).
- Buttons and other controls are at least 24px by 24px (WCAG 2.2 AA).
- The page uses no animation when the system asks for reduced motion.
- The page works in Windows high-contrast mode (forced colours).
- On a narrow screen, the page uses a mobile layout.

## Languages

- The page is in 13 languages. The server sets the `lang` attribute of the page.
- Arabic shows from right to left. The server sets `dir="rtl"`.
- The translations other than English are machine drafts. A native speaker must review each one.

[documentation/interface.md](documentation/interface.md) tells how to choose a language and a theme.

## What the tests check

The tests check the static HTML and CSS of the pages. CI runs them on each push and each pull request.

`internal/web/a11y_test.go` checks that:

- each dialog has an `aria-labelledby` that names an element that exists;
- no CSS rule removes the focus outline;
- no font size is in `px`;
- the pages do not use ARIA patterns that promise more than the page does, for example `role="grid"` or `aria-haspopup`;
- the main page has the skip link, the live region, a `<main>` element and one `h1`.

`internal/web/theme_test.go` checks the contrast of each theme.

The tests do not replace a check in a real browser with a keyboard and a screen reader.

## Known limits

- A screen reader cannot read the VM console. The console is a picture of the screen of the VM.
- The console page has fewer features than the main page. For example, it has no skip link.
- Error messages from TrueNAS and from libvirt stay in English.

## Report a problem

Open an issue on GitHub. Give this information:

1. The browser and its version.
2. The assistive technology and its version, for example a screen reader.
3. The part of the page.
4. The steps that show the problem.
5. What you expected.
