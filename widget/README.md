# The widget

Adds the suggestions to an address form you already have. Two files to copy to your site, no
dependency and no build step: [`placesonar.js`](placesonar.js) and [`placesonar.css`](placesonar.css).

```html
<link rel="stylesheet" href="/placesonar.css">
<script src="/placesonar.js"></script>
<script>
  PlaceSonar.attach({
    url: "https://geo.example.com",
    token: () => fetch("/placesonar-token").then((r) => r.json()).then((answer) => answer.token),
    input: "#address",
    fields: { address: "#address", postcode: "#postcode", city: "#city", country: "#country" },
    countrycode: "fr",
  });
</script>
```

In a module, `import "./placesonar.js"` gives the same global `PlaceSonar`.

**Try it** with the service running on this machine: `python3 widget/example-server.py`, then open
<http://localhost:8090> ([`example.html`](example.html)).

## The token

Your server makes it, the page asks for it: [`example-server.py`](example-server.py) does it in Python,
and here it is in PHP, as `placesonar-token.php`:

```php
<?php
// First, on a real site: check the session of the visitor, and limit the number of calls.
$b64url = fn(string $s) => rtrim(strtr(base64_encode($s), '+/', '-_'), '=');
$payload = $b64url(json_encode([
    'o' => 'https://shop.example', // origin of your pages, from your settings: never from the request
    'sid' => 'my-shop',            // the quota is per sid
    'exp' => time() + 600,
], JSON_UNESCAPED_SLASHES));
$signature = $b64url(hash_hmac('sha256', $payload, getenv('PLACESONAR_HMAC_SECRET'), true));
header('Content-Type: application/json');
header('Cache-Control: no-store');
echo json_encode(['token' => "$payload.$signature"]);
```

Give `token` a function: it is called at the first search, then once each time the service refuses the
token (`401`), so a page can stay open for hours. A text works too, until it expires.

**Never put the secret or a server token in a page**: anyone could copy it and use it from anywhere. The
widget refuses server tokens.

## Options

| Option | |
|---|---|
| `url` | Address of the service. `"/"` when your front serves `/suggestion` on the same origin. |
| `token` | Function that returns a browser token, or a promise of one; or the token itself. |
| `input` | The field where the address is typed: a selector or an element. |
| `fields` | What to fill in, selectors or elements: `address` (number and street, in the order of the country), `housenumber`, `street`, `postcode`, `city`, `district`, `state`, `country`, `countrycode`, `lat`, `lon`, `label`. When `input` is none of them, it receives the label. |
| `countrycode` | Search in one country: `"fr"`, or a function such as `() => document.querySelector("#country").value`. Ignored when it is not a 2-letter code. |
| `lang` | Language of the names (`fr`, `en`, `de`) and of the widget. Default: the `lang` of the page. |
| `limit` | Number of suggestions, 1 to 20. Default: the one of the service (8). |
| `minChars`, `delay` | Characters needed to search (3), and pause in the typing, in ms (250). |
| `onSelect(suggestion)` | After the form is filled in, with the [suggestion](../README.md#200-ok) of the service. |
| `onError(error)` | A search failed. Nothing is shown to the customer: use it for your statistics. |
| `texts` | Replaces some texts: `list`, `count` (a function), `none`, `unverified`, `filled`, `ban`. |
| `attribution` | `false` hides the credit of the data, **only if the page shows it elsewhere**: the [licence](../README.md#data-licence) requires it. |

`attach` returns an object whose `destroy()` puts the field back as it was.

## What to expect

- **The form always works by hand.** During an outage or over a quota, there are just no suggestions. A
  `429` or a `5xx` is tried once more, a refused token stops the searches for 10 seconds, and a search
  lasts 8 seconds at most.
- **Every field of `fields` is replaced**, emptied when the suggestion has no such value (choosing a city
  empties the street). A `<select>` is matched on the value or the text of its options, and left alone
  when none matches.
- **`input` and `change` events** are sent for each field, so React, Vue and validation scripts see the
  new values.
- **An unverified number** (`housenumber_unverified`) is filled in like any other. The list says so;
  `onSelect` lets you ask for a confirmation.
- **Keyboard**: up and down to choose, Enter or Tab to accept, Escape to close. Enter sends the form when
  nothing is highlighted. It follows the ARIA *combobox* pattern, and announces the number of results.
- **The browser's own address autofill** is turned off on `input` (`autocomplete="off"`), or both lists
  would overlap. The other fields keep theirs.
- **Content-Security-Policy**: no inline style nor script, works with Trusted Types. Allow the address of
  the service in `connect-src`.
- The list is placed next to the field in the page: an ancestor with `overflow: hidden` cuts it.

Browsers: the versions of Chrome, Edge, Firefox and Safari since mid-2023.

## Colors

The font is the one of the form, the colors are those of the browser, light or dark according to the
[`color-scheme`](https://developer.mozilla.org/docs/Web/CSS/color-scheme) of your page. If your dark theme
does not set it, or to use your colors:

```css
:root {
  --placesonar-background: #fff;
  --placesonar-color: #1b1b1b;
  --placesonar-muted: #555;     /* postcode, city, credit */
  --placesonar-border: #ccc;
  --placesonar-active: #eef4ff; /* highlighted suggestion */
  --placesonar-radius: 4px;
  --placesonar-z-index: 1000;
}
```

## Tests

`scripts/check.sh widget` runs `tests/` in a real Chromium, with Docker only.
