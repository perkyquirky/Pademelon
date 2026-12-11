# Translations

This folder holds the text of the Pademelon pages, one JSON file for each language.

- `en.json` is the source. Every other file has a subset of its keys.
- A key that a translation does not have shows in English.
- Each file other than `en.json` has a `_meta` key. The `_meta` key is a note for translators. The page does not use it.

The files that Claude made are machine drafts. Their `_meta` key says so. A native speaker must review each draft.

## How the page gets the text

The server reads the language from the `pademelon_lang` cookie. If there is no cookie, the server uses the `Accept-Language` header of the browser. If no language matches, the server uses English.

The server puts `en.json` and the catalog of the chosen language into the page. The language picker in settings sets the cookie and loads the page again.

## Keys

A key has a prefix and a name, for example `vm.disk_full`.

- `common.` keys are short words that many dialogs share, for example `common.close`.
- `srv.` keys are messages that the server sends in English. The page translates a server message only if the English text is the same as the `srv.` text. Do not change the English text of a `srv.` key. If you do, the server message stays in English.
- The other prefixes are the part of the page, for example `create.`, `edit.`, `task.` and `vnc.`.

## Placeholders

A word in braces, for example `{name}` or `{count}`, is a placeholder. The page puts a value there.

- Keep each placeholder in the translation. Do not translate the word in the braces.
- You can move a placeholder to a different place in the sentence.
- Text such as `{dataset, url, name, sha256}` in a `srv.` message is part of the message. Keep it as it is.

The test fails if a translation has different placeholders from the English text.

## Plurals

Some keys end in `.one` and `.other`, for example `task.keep_days.one` and `task.keep_days.other`. The page picks the form from the number in `{count}`, with the plural rules of the language.

Give the forms that your language uses:

| Form | Example languages |
|---|---|
| `one`, `other` | English, German, Spanish, Hindi |
| `one`, `few`, `many`, `other` | Russian, Polish |
| `zero`, `one`, `two`, `few`, `many`, `other` | Arabic |
| `other` only | Chinese, Japanese, Korean |

To add a form, use the base of the key with the name of the form, for example `task.keep_days.few`. The English file must have the `.other` key.

## HTML in a text

A few keys hold HTML, for example `<b>pademelon</b>`. Keep the same tags in the translation. The test fails if the tags are different.

## Check a translation

Run this command from the root of the repository:

```
go test ./internal/web -run I18n -v
```

The test does these checks:

- Each key in a translation is in `en.json`.
- Each translation has the same placeholders as the English text.
- The English text in the HTML is the same as the text in `en.json`.
- Each key that the page uses is in `en.json`.
- Each `srv.` text is still a message in the Go code.

The test also shows how many texts each language has, and how many are missing. A missing text is not an error.

## Add a language

1. Make a file with the BCP 47 tag of the language as its name, for example `nl.json`.
2. Add a `_meta` key with a note about the state of the translation.
3. Add the language to the `languages` list in `internal/web/i18n.go`. Give the name of the language in that language, for example `Nederlands`.
4. If the script reads from right to left, set `RTL: true`.
5. Run the test.

## Add a text to the page

1. Add the key and the English text to `en.json`.
2. In static HTML, add a `data-i18n="key"` attribute to the element. Keep the English text in the HTML.
3. For an attribute, use `data-i18n-title`, `data-i18n-placeholder`, `data-i18n-aria` or `data-i18n-label`.
4. In JavaScript, use `tr("key", {name: value})` for plain text.
5. Use `trh("key", {name: value})` for text that goes into HTML. `trh` escapes the text and the values.
6. Run the test.
