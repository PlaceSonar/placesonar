// Tests of the widget in a real browser, driven through its debugging port: real focus,
// real keys, real CORS, and a strict Content-Security-Policy. No dependency.
//   scripts/check.sh widget
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { after, before, describe, test } from "node:test";

const PAGE = "http://localhost:8001";
const SERVICE = "http://localhost:8002"; // another origin, as in production
const BROWSER = "http://localhost:9222";
const CSP = "default-src 'none'; script-src 'self'; style-src 'self'; form-action 'self'; " +
  `connect-src ${SERVICE} http://localhost:8003; require-trusted-types-for 'script'`;

const FORM = `
  <form action="/sent">
    <label>Address <input id="address" name="address"></label>
    <input id="postcode" value="old"> <input id="city" value="old">
    <select id="country"><option value="">Choose</option><option value="de">Allemagne</option>
      <option value="fr">France</option></select>
    <input id="lat" type="hidden"> <button>Order</button>
  </form>`;
const FIELDS = "{ address: '#address', postcode: '#postcode', city: '#city', country: '#country', lat: '#lat' }";

const paix = {
  label: "12 Rue de la Paix, 75002 Paris, France", housenumber: "12", street: "Rue de la Paix",
  postcode: "75002", city: "Paris", district: null, state: "Île-de-France", country: "France",
  countrycode: "FR", lat: 48.8689, lon: 2.3299, type: "house", score: 2090,
};
const street = { ...paix, label: "Rue de la Paix, 44000 Nantes, France", housenumber: "", postcode: "44000", city: "Nantes" };

// ---- Servers: the page of the shop, and a service whose answers each test decides.
const services = new Map(); // test name, first segment of the path → its state
const servers = [];

const page = createServer(async (req, res) => {
  const { pathname, searchParams } = new URL(req.url, PAGE);
  if (pathname === "/page") {
    res.writeHead(200, { "Content-Type": "text/html; charset=utf-8", "Content-Security-Policy": CSP });
    return res.end(`<!doctype html><html lang="${searchParams.get("lang") ?? "en"}"><title>shop</title>
      <link rel="stylesheet" href="/placesonar.css"><script src="/placesonar.js"></script>${searchParams.get("body")}`);
  }
  if (pathname === "/sent") return res.end("sent");
  const type = { "/placesonar.js": "text/javascript", "/placesonar.css": "text/css" }[pathname];
  if (!type) return res.writeHead(404).end();
  res.writeHead(200, { "Content-Type": type });
  res.end(await readFile(new URL(`..${pathname}`, import.meta.url)));
});

const service = createServer(async (req, res) => {
  const { pathname, searchParams } = new URL(req.url, SERVICE);
  const [, name, last] = pathname.split("/");
  const state = services.get(name);
  res.setHeader("Access-Control-Allow-Origin", "*");
  res.setHeader("Access-Control-Expose-Headers", "Retry-After");
  if (req.method === "OPTIONS") {
    res.writeHead(204, {
      "Access-Control-Allow-Methods": "GET",
      "Access-Control-Allow-Headers": "X-PlaceSonar-Token, Content-Type",
    });
    return res.end();
  }
  const call = {
    q: searchParams.get("q"), params: Object.fromEntries(searchParams), path: last,
    token: req.headers["x-placesonar-token"], origin: req.headers.origin, cancelled: false,
  };
  res.on("close", () => { call.cancelled = !res.writableFinished; });
  state.calls.push(call);
  const { status = 200, after: delay = 0, retryAfter, suggestions } = state.answer(call) ?? {};
  await new Promise((resolve) => setTimeout(resolve, delay));
  if (retryAfter) res.setHeader("Retry-After", retryAfter);
  if (status === 204) return res.writeHead(204).end();
  res.writeHead(status, { "Content-Type": "application/json; charset=utf-8" });
  res.end(JSON.stringify(status === 200 ? { count: suggestions.length, suggestions } : { error: "no" }));
});

before(async () => {
  for (const [server, port] of [[page, 8001], [service, 8002]]) {
    await new Promise((resolve) => server.listen(port, resolve));
    servers.push(server);
  }
  await until(() => fetch(`${BROWSER}/json/version`).then((r) => r.ok, () => false), "the browser to start");
});
after(() => servers.forEach((server) => { server.closeAllConnections(); server.close(); }));

async function until(check, what, timeout = 10000) {
  const end = Date.now() + timeout;
  for (;;) {
    const value = await check();
    if (value) return value;
    if (Date.now() > end) assert.fail(`timeout: ${what}`);
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
}
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// ---- One tab per test
async function openTab(name, { body = FORM, lang = "en", options = "", answer = () => ({ suggestions: [paix, street] }) } = {}) {
  const state = { calls: [], answer };
  services.set(name, state);
  const tab = await fetch(`${BROWSER}/json/new?about:blank`, { method: "PUT" }).then((r) => r.json());
  const socket = new WebSocket(tab.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { socket.onopen = resolve; socket.onerror = reject; });
  const waiting = new Map();
  const problems = []; // exceptions and violations of the policy
  let lastId = 0;
  socket.onmessage = ({ data }) => {
    const { id, result, error, method, params } = JSON.parse(data);
    if (id) {
      const { resolve, reject } = waiting.get(id);
      if (error) reject(new Error(error.message));
      else resolve(result);
    } else if (method === "Runtime.exceptionThrown") problems.push(params.exceptionDetails.exception?.description);
    else if (method === "Log.entryAdded" && params.entry.source === "security") problems.push(params.entry.text);
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    waiting.set(++lastId, { resolve, reject });
    socket.send(JSON.stringify({ id: lastId, method, params }));
  });
  const run = async (expression) => {
    const { result, exceptionDetails } = await send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true, userGesture: true });
    if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
    return result.value;
  };
  const codes = { ArrowDown: 40, ArrowUp: 38, ArrowLeft: 37, Enter: 13, Escape: 27, Tab: 9, Backspace: 8 };
  const t = {
    calls: state.calls,
    problems,
    run,
    async key(key, params = {}) {
      const event = { key, code: key, windowsVirtualKeyCode: codes[key], ...params };
      await send("Input.dispatchKeyEvent", { type: "keyDown", ...event, ...(key === "Enter" && { text: "\r" }) });
      await send("Input.dispatchKeyEvent", { type: "keyUp", ...event });
    },
    async type(text, delay = 0) {
      for (const char of text) {
        await send("Input.dispatchKeyEvent", { type: "keyDown", key: char, text: char });
        await send("Input.dispatchKeyEvent", { type: "keyUp", key: char });
        if (delay) await sleep(delay);
      }
    },
    async replace(text) { // in one go, like a paste
      await run("document.querySelector('#address').select()");
      await send("Input.insertText", { text });
    },
    async click(selector) {
      const [x, y] = await run(`(() => { const r = document.querySelector(${JSON.stringify(selector)}).getBoundingClientRect();
        return [r.x + r.width / 2, r.y + r.height / 2]; })()`);
      for (const type of ["mousePressed", "mouseReleased"]) await send("Input.dispatchMouseEvent", { type, x, y, button: "left", clickCount: 1 });
    },
    value: (id) => run(`document.getElementById("${id}").value`),
    input: (attribute) => run(`document.querySelector("#address").getAttribute("${attribute}")`),
    focused: () => run("document.activeElement.id || document.activeElement.tagName"),
    status: () => run("document.querySelector('.placesonar-status').textContent"),
    texts: () => run(`document.querySelector(".placesonar-popup").checkVisibility()
      ? Array.from(document.querySelectorAll(".placesonar-popup [role=option]"), (o) => o.textContent) : []`),
    listed: (count) => until(async () => (await t.texts()).length === count, `${name}: ${count} suggestions, calls: ${JSON.stringify(state.calls)}`),
    called: (count) => until(() => state.calls.length >= count, `${name}: ${count} calls`),
    sent: () => run("location.pathname === '/sent'"),
    close: () => { socket.close(); return fetch(`${BROWSER}/json/close/${tab.id}`); },
  };
  await Promise.all([send("Runtime.enable"), send("Page.enable"), send("Log.enable"), send("Emulation.setFocusEmulationEnabled", { enabled: true })]);
  await send("Page.navigate", { url: `${PAGE}/page?${new URLSearchParams({ body, lang })}` });
  await until(() => run("document.readyState === 'complete' && Boolean(globalThis.PlaceSonar)"), "the page");
  await run(`globalThis.errors = []; globalThis.tokens = 0; globalThis.events = [];
    for (const type of ["input", "change"]) document.addEventListener(type, (e) => events.push(type + " " + e.target.id));
    globalThis.widget = PlaceSonar.attach({
      url: "${SERVICE}/${name}/", input: "#address", fields: ${FIELDS}, token: () => "token-" + ++tokens,
      onError: (e) => errors.push(e.message), ${options} });
    document.querySelector("#address").focus();`);
  return t;
}

function check(name, options, body) {
  const id = name.replace(/\W+/g, "-");
  test(name, { timeout: 40000 }, async () => {
    const t = await openTab(id, options);
    try {
      await body(t);
      assert.deepEqual(t.problems, [], "exceptions, or violations of the Content-Security-Policy");
    } finally {
      await t.close();
    }
  });
}

describe("widget", { concurrency: 8 }, () => {
  check("fills in the form with the keyboard, without sending it", { options: "countrycode: 'FR', limit: 5," }, async (t) => {
    assert.deepEqual(await Promise.all(["role", "aria-autocomplete", "aria-expanded", "autocomplete"].map(t.input)),
      ["combobox", "list", "false", "off"]);
    await t.type("12 rue de la paix");
    await t.listed(2);
    assert.deepEqual(await t.texts(), [paix.label, street.label]);
    assert.equal(t.calls.length, 1, "one call for a query typed in one go");
    assert.deepEqual(t.calls[0].params, { q: "12 rue de la paix", lang: "en", countrycode: "fr", limit: "5" });
    assert.equal(t.calls[0].path, "suggestion");
    assert.equal(t.calls[0].origin, PAGE);
    assert.equal(t.calls[0].token, "token-1");
    assert.equal(await t.input("aria-expanded"), "true");
    assert.equal(await t.input("aria-activedescendant"), null, "nothing is chosen for the user");
    assert.match(await t.status(), /^2 suggestions/);
    assert.equal(await t.run(`document.getElementById(document.querySelector("#address").getAttribute("aria-controls")).getAttribute("role")`), "listbox");

    const active = () => t.run(`(() => { const o = document.getElementById(document.querySelector("#address").getAttribute("aria-activedescendant"));
      return o && [o.getAttribute("role"), o.getAttribute("aria-selected"), o.textContent, document.querySelectorAll("[aria-selected=true]").length]; })()`);
    await t.key("ArrowDown");
    assert.deepEqual(await active(), ["option", "true", paix.label, 1]);
    await t.key("ArrowDown");
    assert.deepEqual(await active(), ["option", "true", street.label, 1]);
    await t.key("ArrowDown");
    assert.deepEqual(await active(), ["option", "true", paix.label, 1], "back to the first one");
    await t.key("ArrowUp");
    assert.deepEqual(await active(), ["option", "true", street.label, 1]);
    await t.key("ArrowLeft");
    assert.equal(await active(), null, "back to the text");
    await t.key("ArrowDown");

    await t.run("events.length = 0");
    await t.key("Enter");
    assert.equal(await t.sent(), false);
    assert.deepEqual(await Promise.all(["address", "postcode", "city", "country", "lat"].map(t.value)),
      ["12 Rue de la Paix", "75002", "Paris", "fr", "48.8689"]);
    assert.deepEqual(await t.run("events"), ["country", "address", "postcode", "city", "lat"].flatMap((f) => [`input ${f}`, `change ${f}`]));
    assert.deepEqual(await t.texts(), []);
    assert.equal(await t.input("aria-expanded"), "false");
    assert.equal(await t.status(), "Address filled in");
    await sleep(500);
    assert.equal(t.calls.length, 1, "filling in the form starts no search");

    await t.key("Enter");
    await until(t.sent, "the form to be sent, once nothing is highlighted");
  });

  check("Enter sends the form when no suggestion is highlighted", {}, async (t) => {
    await t.type("12 rue");
    await t.listed(2);
    await t.key("Enter");
    await until(t.sent, "the form to be sent");
  });

  check("click", { options: "onSelect: (s) => { globalThis.selected = s; }," }, async (t) => {
    await t.type("12 rue");
    await t.listed(2);
    await t.click(".placesonar-option:nth-child(2)");
    assert.equal(await t.value("address"), "Rue de la Paix");
    assert.equal(await t.value("city"), "Nantes");
    assert.equal(await t.focused(), "address");
    assert.equal(await t.run("selected.label"), street.label);
  });

  check("Tab takes the highlighted suggestion and moves on", {}, async (t) => {
    await t.type("12 rue");
    await t.listed(2);
    await t.key("Tab");
    assert.equal(await t.value("address"), "12 rue", "nothing was highlighted");
    assert.deepEqual(await t.texts(), []);
    await t.key("Tab", { modifiers: 8 });
    await t.key("ArrowDown"); // the same list, without a new call
    await t.listed(2);
    await t.key("Tab");
    assert.equal(await t.value("address"), "12 Rue de la Paix");
    assert.equal(await t.focused(), "postcode");
    assert.equal(t.calls.length, 1);
  });

  check("Escape closes the list, not the dialog", {
    body: `<dialog>${FORM}</dialog>`,
  }, async (t) => {
    await t.run("document.querySelector('dialog').showModal(); document.querySelector('#address').focus()");
    await t.type("12 rue");
    await t.listed(2);
    assert.equal(await t.run(`(() => { const r = document.querySelector(".placesonar-option").getBoundingClientRect();
      return document.elementFromPoint(r.x + 5, r.y + 5).closest(".placesonar-option") !== null; })()`), true, "shown above the dialog");
    await t.key("Escape");
    assert.deepEqual(await t.texts(), []);
    assert.equal(await t.run("document.querySelector('dialog').open"), true);
    assert.equal(await t.value("address"), "12 rue");
  });

  check("Escape cancels the search", { answer: () => ({ suggestions: [paix], after: 300 }) }, async (t) => {
    await t.type("12 rue");
    await t.called(1);
    await t.key("Escape");
    await sleep(500);
    assert.deepEqual(await t.texts(), []);
    assert.equal(await t.value("address"), "12 rue");
  });

  check("the list is right under the field, as wide as it", {
    body: `<div id="pad">${FORM}</div>`,
  }, async (t) => {
    await t.run(`const s = document.querySelector("#pad").style; s.position = "relative"; s.margin = "70px"; s.padding = "30px"`);
    await t.type("12 rue");
    await t.listed(2);
    const [input, popup] = await t.run(`["#address", ".placesonar-popup"].map((s) => {
      const r = document.querySelector(s).getBoundingClientRect(); return [r.left, r.width, r.top, r.bottom]; })`);
    assert.deepEqual(popup.slice(0, 2), input.slice(0, 2));
    assert.ok(popup[2] - input[3] >= 0 && popup[2] - input[3] < 8, `${popup[2]} under ${input[3]}`);
    assert.equal(await t.run("document.querySelector('label').contains(document.querySelector('.placesonar'))"), false);
  });

  check("few characters, spaces and too long texts are not searched", {}, async (t) => {
    await t.type(" 12  ");
    await sleep(500);
    assert.equal(t.calls.length, 0);
    await t.type("r");
    await t.listed(2);
    await t.type(" ");
    await sleep(500);
    assert.equal(t.calls.length, 1, "a space at the end asks nothing new");
    assert.equal((await t.texts()).length, 2);
    await t.replace("12");
    assert.deepEqual(await t.texts(), []);
    await t.replace("a".repeat(121));
    await sleep(500);
    assert.equal(t.calls.length, 1);
  });

  check("an outdated answer is cancelled and never shown", {
    answer: ({ q }) => (q === "12 rue" ? { suggestions: [paix, street, paix], after: 900 } : { suggestions: [street], after: 100 }),
  }, async (t) => {
    await t.type("12 rue");
    await t.called(1);
    await t.type(" de");
    await t.listed(1);
    await sleep(900);
    assert.deepEqual(await t.texts(), [street.label]);
    assert.equal(t.calls[0].cancelled, true);
    assert.deepEqual(await t.run("errors"), []);
  });

  check("the list goes away as soon as another address is typed", {
    answer: ({ q }) => ({ suggestions: [paix], after: q.startsWith("12") ? 0 : 400 }),
  }, async (t) => {
    await t.type("12 rue");
    await t.listed(1);
    await t.type(" de");
    assert.equal((await t.texts()).length, 1, "kept while the same address is being completed");
    await t.replace("5 avenue");
    assert.deepEqual(await t.texts(), []);
    await t.listed(1);
  });

  check("leaving the field cancels the search", { answer: () => ({ suggestions: [paix], after: 300 }) }, async (t) => {
    await t.type("12 rue");
    await t.called(1);
    await t.key("Tab");
    await sleep(500);
    assert.deepEqual(await t.texts(), []);
    assert.equal(t.calls[0].cancelled, true);
  });

  check("nothing found", { answer: () => ({ status: 204 }) }, async (t) => {
    await t.type("12 rue");
    await until(async () => (await t.status()) === "No suggestion", "the message");
    assert.deepEqual(await t.texts(), []);
    assert.deepEqual(await t.run("errors"), []);
  });

  check("an expired token is renewed once", {
    answer: ({ token }) => (token === "token-1" ? { status: 401 } : { suggestions: [paix] }),
  }, async (t) => {
    await t.type("12 rue");
    await t.listed(1);
    assert.deepEqual(t.calls.map((c) => c.token), ["token-1", "token-2"]);
    await t.type(" de");
    await t.called(3);
    assert.equal(t.calls[2].token, "token-2", "the new one is kept");
    assert.equal(await t.run("tokens"), 2);
  });

  check("a token refused again is not asked in a loop", { answer: () => ({ status: 401 }) }, async (t) => {
    await t.type("12 rue");
    await until(() => t.run("errors.length"), "the error");
    await t.type(" de");
    await sleep(500);
    assert.equal(t.calls.length, 2);
    assert.equal(await t.run("tokens"), 2);
    assert.equal(await t.value("address"), "12 rue de");
  });

  const server = `${Buffer.from('{"aud":"server","sid":"x","exp":9999999999}').toString("base64url")}.c2ln`;
  check("a server token is never sent", { options: `token: () => "${server}",` }, async (t) => {
    await t.type("12 rue");
    await until(() => t.run("errors.length"), "the error");
    assert.match(await t.run("errors[0]"), /server token/);
    assert.equal(t.calls.length, 0);
  });

  check("a token given as text", {
    options: "token: 'abc',", answer: ({ q }) => (q === "12 rue" ? { suggestions: [paix] } : { status: 401 }),
  }, async (t) => {
    await t.type("12 rue");
    await t.listed(1);
    assert.equal(t.calls[0].token, "abc");
    await t.type(" de");
    await until(() => t.run("errors.length"), "the error");
    assert.deepEqual(await t.texts(), []);
    assert.equal(t.calls.length, 2);
  });

  check("a token function that fails", { options: "token: () => Promise.reject(new Error('no session'))," }, async (t) => {
    await t.type("12 rue");
    await until(() => t.run("errors.length"), "the error");
    assert.equal(t.calls.length, 0);
  });

  let refusals = 0;
  check("a quota is retried once, after Retry-After", {
    answer: () => (refusals++ ? { suggestions: [paix] } : { status: 429, retryAfter: "1" }),
  }, async (t) => {
    await t.type("12 rue");
    await t.called(1);
    await sleep(600);
    assert.equal(t.calls.length, 1);
    await t.listed(1);
    assert.equal(t.calls.length, 2);
  });

  check("an outage leaves the form usable", { answer: ({ q }) => (q === "12 rue" ? { suggestions: [paix] } : { status: 502 }) }, async (t) => {
    await t.type("12 rue");
    await t.listed(1);
    await t.type(" de");
    await until(() => t.run("errors.length"), "the error");
    assert.equal(t.calls.length, 3, "one retry");
    assert.deepEqual(await t.texts(), []);
    await t.type(" la Paix");
    assert.equal(await t.value("address"), "12 rue de la Paix");
    await t.key("Enter");
    await until(t.sent, "the form to be sent");
  });

  check("no service at all", { options: "url: 'http://localhost:8003'," }, async (t) => {
    await t.type("12 rue");
    await until(() => t.run("errors.length"), "the error");
    await t.key("Enter");
    await until(t.sent, "the form to be sent");
  });

  check("a service that never answers", { answer: () => ({ suggestions: [paix], after: 12000 }) }, async (t) => {
    await t.type("12 rue");
    await until(() => t.run("errors.length"), "the end of the wait", 10000);
    assert.equal(t.calls[0].cancelled, true);
  });

  check("the texts of the service are never read as HTML", {
    answer: () => ({ suggestions: [{ ...paix, label: "<img src=x onerror=hacked=1>, <b>Paris</b>", city: "<b>Paris</b>" }] }),
  }, async (t) => {
    await t.type("12 rue");
    await t.listed(1);
    assert.deepEqual(await t.texts(), ["<img src=x onerror=hacked=1>, <b>Paris</b>"]);
    assert.equal(await t.run("document.querySelectorAll('.placesonar img, .placesonar b').length"), 0);
    await t.key("ArrowDown");
    await t.key("Enter");
    assert.equal(await t.value("city"), "<b>Paris</b>");
  });

  check("an unverified number is usable, and says so", {
    lang: "fr", answer: () => ({ suggestions: [{ ...paix, housenumber_unverified: true }, street] }),
  }, async (t) => {
    await t.type("12 rue");
    await t.listed(2);
    assert.deepEqual(await t.texts(), [`${paix.label} numéro non vérifié`, street.label]);
    assert.match(await t.status(), /^2 suggestions, utilisez/);
    await t.key("ArrowDown");
    await t.key("Enter");
    assert.equal(await t.value("address"), "12 Rue de la Paix");
    assert.equal(await t.status(), "Adresse remplie, numéro non vérifié");
  });

  const credit = `(() => { const c = document.querySelector(".placesonar-credit");
    return c.checkVisibility() ? [c.textContent, c.querySelector("a").href] : null; })()`;
  check("the credit of the data", { answer: ({ q }) => ({ suggestions: [q === "12 rue" ? paix : { ...paix, source: "ban" }] }) }, async (t) => {
    await t.type("12 rue");
    await t.listed(1);
    const link = "https://www.openstreetmap.org/copyright";
    assert.deepEqual(await t.run(credit), ["© OpenStreetMap contributors", link]);
    await t.replace("5 rue");
    await t.listed(1);
    assert.deepEqual(await t.run(credit), ["© OpenStreetMap contributors · Base Adresse Nationale", link]);
  });

  check("the credit shown elsewhere", { options: "attribution: false," }, async (t) => {
    await t.type("12 rue");
    await t.listed(2);
    assert.equal(await t.run(credit), null);
  });

  check("number after the street, missing values, country unknown to the form", {
    answer: ({ q }) => ({ suggestions: [q === "haupt" ? { ...paix, street: "Hauptstraße", postcode: "", countrycode: "DE", country: "Deutschland" }
      : { ...paix, countrycode: "LU", country: "Luxembourg" }] }),
  }, async (t) => {
    await t.type("haupt");
    await t.listed(1);
    await t.key("ArrowDown");
    await t.key("Enter");
    assert.deepEqual(await Promise.all(["address", "postcode", "country"].map(t.value)), ["Hauptstraße 12", "", "de"]);
    await t.replace("12 rue");
    await t.listed(1);
    await t.key("ArrowDown");
    await t.key("Enter");
    assert.equal(await t.value("country"), "de", "left as it was");
  });

  check("a search field that is not one of the fields gets the label", { options: "fields: { city: '#city' }," }, async (t) => {
    await t.type("12 rue");
    await t.listed(2);
    await t.key("ArrowDown");
    await t.key("Enter");
    assert.deepEqual([await t.value("address"), await t.value("city")], [paix.label, "Paris"]);
  });

  // React replaces the `value` property of the element to know what it wrote itself, and
  // ignores the events that come with a value it has already seen.
  check("the change is seen by React", {}, async (t) => {
    await t.run(`(() => { const el = document.querySelector("#city"); let seen = el.value; globalThis.changes = [];
      const { get, set } = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value");
      Object.defineProperty(el, "value", { configurable: true, get() { return get.call(this); }, set(v) { seen = v; set.call(this, v); } });
      el.addEventListener("input", () => { if (get.call(el) !== seen) changes.push(get.call(el)); }); })()`);
    await t.type("12 rue");
    await t.listed(2);
    await t.key("ArrowDown");
    await t.key("Enter");
    assert.deepEqual(await t.run("changes"), ["Paris"]);
  });

  check("the country chosen in the form", { options: "countrycode: () => document.querySelector('#country').value," }, async (t) => {
    await t.type("12 rue");
    await t.called(1);
    assert.equal(t.calls[0].params.countrycode, undefined);
    await t.run("document.querySelector('#country').value = 'de'");
    await t.type(" de");
    await t.called(2);
    assert.equal(t.calls[1].params.countrycode, "de");
  });

  check("attached twice, then removed", {}, async (t) => {
    await t.run(`globalThis.widget = PlaceSonar.attach({ url: "${SERVICE}/attached-twice-then-removed", token: "abc", input: document.querySelector("#address") })`);
    await t.type("12 rue");
    await t.listed(2);
    assert.equal(t.calls.length, 1);
    assert.equal(await t.run("document.querySelectorAll('.placesonar').length"), 1);
    await t.run("widget.destroy()");
    assert.deepEqual(await Promise.all(["role", "autocomplete", "aria-expanded", "aria-controls"].map(t.input)), [null, null, null, null]);
    assert.equal(await t.run("document.querySelectorAll('.placesonar').length"), 0);
    await t.type(" de");
    await sleep(400);
    assert.equal(t.calls.length, 1);
  });

  check("a mistake in the options is told at once", {}, async (t) => {
    const attach = (options) => t.run(`try { PlaceSonar.attach({ url: "/", token: "a", input: "#address", ${options} }); "" } catch (e) { e.message }`);
    assert.match(await attach("input: '#none'"), /input not found: #none/);
    assert.match(await attach("fields: { zip: '#postcode' }"), /unknown field "zip"/);
    assert.match(await attach("token: ''"), /token is missing/);
  });

  check("import", {}, async (t) => {
    assert.equal(await t.run("delete globalThis.PlaceSonar; import('/placesonar.js').then(() => typeof PlaceSonar.attach)"), "function");
  });
});
