/*!
 * PlaceSonar address autocomplete: adds suggestions to an existing address form.
 * No dependency, no build step. Documentation: widget/README.md
 *
 *   PlaceSonar.attach({ url, token, input, fields })
 */
(() => {
  "use strict";

  const SEARCH_TIMEOUT = 8000; // ms, retry included
  const TOKEN_PAUSE = 10000; // ms without any request after a refused token
  const MAX_LENGTH = 120; // longer queries are refused by the service

  const TEXTS = {
    en: {
      list: "Address suggestions",
      count: (n) => (n === 1 ? "1 suggestion" : `${n} suggestions`) + ", use the up and down arrows",
      none: "No suggestion",
      unverified: "number not verified",
      filled: "Address filled in",
    },
    fr: {
      list: "Suggestions d’adresses",
      count: (n) => (n === 1 ? "1 suggestion" : `${n} suggestions`) + ", utilisez les flèches haut et bas",
      none: "Aucune suggestion",
      unverified: "numéro non vérifié",
      filled: "Adresse remplie",
    },
    de: {
      list: "Adressvorschläge",
      count: (n) => (n === 1 ? "1 Vorschlag" : `${n} Vorschläge`) + ", mit den Pfeiltasten auswählen",
      none: "Kein Vorschlag",
      unverified: "Hausnummer nicht geprüft",
      filled: "Adresse übernommen",
    },
  };

  // Countries that write the house number after the street (same list as the service).
  const NUMBER_LAST = new Set(
    "at be bg ch cz de dk ee es fi gr hr hu is it li lt lv nl no pl pt ro rs se si sk".split(" "));

  // What each key of `fields` receives. The country goes first: changing it makes
  // some forms rebuild the other fields.
  const VALUES = {
    countrycode: (s) => s.countrycode,
    country: (s) => s.country,
    state: (s) => s.state,
    address: (s) => (NUMBER_LAST.has(String(s.countrycode).toLowerCase())
      ? [s.street, s.housenumber] : [s.housenumber, s.street]).filter(Boolean).join(" "),
    housenumber: (s) => s.housenumber,
    street: (s) => s.street,
    postcode: (s) => s.postcode,
    city: (s) => s.city,
    district: (s) => s.district,
    lat: (s) => s.lat,
    lon: (s) => s.lon,
    label: (s) => s.label,
  };

  const attached = new WeakMap(); // input → its widget
  let lastId = 0;

  const find = (target) => (typeof target === "string" ? document.querySelector(target) : target);
  const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
  const fold = (text) => text.trim().normalize("NFD").replace(/\p{M}/gu, "").toLowerCase();

  // The texts of the service only ever go through textContent.
  function create(parent, className, text = "") {
    const el = document.createElement("div");
    el.className = className;
    el.textContent = text;
    parent.append(el);
    return el;
  }

  // Writes like a user would: the setter of the prototype and the events are what
  // makes React, Vue and others notice the change.
  function write(el, value, synonyms) {
    if (el.tagName === "SELECT") {
      const wanted = synonyms.map(fold);
      const option = Array.from(el.options)
        .find((o) => wanted.includes(fold(o.value)) || wanted.includes(fold(o.text)));
      if (!option) return; // not in the list: the user chooses
      value = option.value;
    }
    const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value")?.set;
    if (setter) setter.call(el, value);
    else el.value = value;
    for (const type of ["input", "change"]) el.dispatchEvent(new Event(type, { bubbles: true }));
  }

  function isServerToken(token) {
    try {
      const payload = token.split(".")[0].replace(/-/g, "+").replace(/_/g, "/");
      return JSON.parse(atob(payload)).aud === "server";
    } catch {
      return false;
    }
  }

  function attach(options) {
    const { url, token, fields = {}, countrycode, limit, minChars = 3, delay = 250 } = options;
    const input = find(options.input);
    if (!input) throw new Error(`PlaceSonar: input not found: ${options.input}`);
    if (typeof url !== "string") throw new Error("PlaceSonar: url is missing");
    if (!token) throw new Error("PlaceSonar: token is missing");
    for (const key of Object.keys(fields)) {
      if (!VALUES[key]) throw new Error(`PlaceSonar: unknown field "${key}", use ${Object.keys(VALUES).join(", ")}`);
    }
    attached.get(input)?.destroy();

    const lang = (options.lang || document.documentElement.lang || "").slice(0, 2).toLowerCase();
    const texts = { ...TEXTS.en, ...TEXTS[lang], ...options.texts };
    const id = `placesonar-${++lastId}`;

    // ---- Elements. Out of the flow, next to the field: they follow it in a dialog or a
    // scrolling panel. Never inside its <label>, whose text names the field.
    const box = document.createElement("div");
    box.className = "placesonar";
    const popup = create(box, "placesonar-popup");
    popup.hidden = true;
    const list = create(popup, "placesonar-list");
    list.id = id;
    list.setAttribute("role", "listbox");
    list.setAttribute("aria-label", texts.list);
    const credit = create(popup, "placesonar-credit");
    const osm = document.createElement("a");
    osm.href = "https://www.openstreetmap.org/copyright";
    osm.target = "_blank";
    osm.rel = "noopener";
    osm.tabIndex = -1; // Tab goes to the next field
    osm.textContent = "© OpenStreetMap contributors";
    const status = create(box, "placesonar-status");
    status.setAttribute("role", "status");
    (input.closest("label") || input).after(box);

    const before = new Map();
    for (const [name, value] of Object.entries({
      role: "combobox", autocomplete: "off", "aria-autocomplete": "list",
      "aria-expanded": "false", "aria-controls": id,
    })) {
      before.set(name, input.getAttribute(name));
      input.setAttribute(name, value);
    }

    // ---- State
    let suggestions = []; // the ones in the list
    let shownText = ""; // the query they answer
    let shownUrl = "";
    let active = -1; // highlighted with the keyboard
    let timer = 0;
    let current = null; // AbortController of the search in progress
    let filling = false;
    let pausedUntil = 0;

    // ---- Token
    let known = typeof token === "string" ? token : "";
    let asking = null;

    function getToken(refused) {
      if (refused && refused === known) known = "";
      if (known) return checkToken(known);
      if (typeof token !== "function") throw new Error("token refused, and no function to renew it");
      asking ??= Promise.resolve().then(token).then(checkToken).then((t) => (known = t))
        .finally(() => { asking = null; });
      return asking;
    }

    function checkToken(t) {
      if (typeof t !== "string" || !t) throw new Error("the token function gave no token");
      if (isServerToken(t)) {
        throw new Error("this is a server token: in a page, anyone can copy it and use it from anywhere. " +
          "Revoke it, and give a browser token");
      }
      return t;
    }

    // ---- Requests
    function requestUrl(q) {
      const target = new URL(`${url.replace(/\/+$/, "")}/suggestion`, document.baseURI);
      const country = typeof countrycode === "function" ? countrycode() : countrycode;
      target.searchParams.set("q", q);
      if (lang) target.searchParams.set("lang", lang);
      if (/^[a-z]{2}$/i.test(country || "")) target.searchParams.set("countrycode", country.toLowerCase());
      if (limit) target.searchParams.set("limit", limit);
      return target.href;
    }

    async function tokenOrPause(refused) {
      try {
        return await getToken(refused);
      } catch (error) {
        pausedUntil = Date.now() + TOKEN_PAUSE;
        console.warn(`PlaceSonar: ${error.message}`);
        throw error;
      }
    }

    async function load(target, signal) {
      let used = await tokenOrPause();
      for (let renewed = false, retried = false; ;) {
        const response = await fetch(target, {
          headers: { "X-PlaceSonar-Token": used },
          signal,
          credentials: "omit",
          referrerPolicy: "origin", // what the service checks when the call is on the same origin
        });
        if (response.status === 204) return [];
        if (response.ok) return (await response.json()).suggestions || [];
        if (response.status === 401) {
          if (renewed) {
            pausedUntil = Date.now() + TOKEN_PAUSE;
            console.warn(`PlaceSonar: new token refused, it must be a browser token signed for ${location.origin}`);
          } else {
            renewed = true;
            used = await tokenOrPause(used);
            continue;
          }
        } else if ((response.status === 429 || response.status >= 500) && !retried) {
          const seconds = Number(response.headers.get("Retry-After")) || 1;
          if (seconds <= 3) {
            retried = true;
            await wait(seconds * 1000);
            continue; // rejects at once if the search was cancelled meanwhile
          }
        }
        throw new Error(`the service answered ${response.status}`);
      }
    }

    async function search(q) {
      cancel();
      if (Date.now() < pausedUntil) return close();
      const mine = current = new AbortController();
      const timeout = setTimeout(() => mine.abort(), SEARCH_TIMEOUT);
      try {
        const target = requestUrl(q);
        const stopped = new Promise((_, reject) => {
          mine.signal.addEventListener("abort", () => reject(new Error("no answer in time")));
        });
        const found = await Promise.race([load(target, mine.signal), stopped]);
        if (current !== mine) return;
        suggestions = found;
        shownText = q;
        shownUrl = target;
        if (found.length) open();
        else close();
        status.textContent = found.length ? texts.count(found.length) : texts.none;
      } catch (error) {
        if (current !== mine) return; // replaced or cancelled, not a failure
        asking = null; // it may be what did not answer
        close(); // the form goes on without suggestions
        options.onError?.(error);
      } finally {
        clearTimeout(timeout);
        if (current === mine) current = null;
      }
    }

    function cancel() {
      clearTimeout(timer);
      const old = current;
      current = null;
      old?.abort();
    }

    // ---- List
    function open() {
      list.replaceChildren();
      suggestions.forEach((s, i) => {
        const option = create(list, "placesonar-option");
        option.id = `${id}-${i}`;
        option.setAttribute("role", "option");
        const label = String(s.label);
        const comma = label.indexOf(", ");
        const main = document.createElement("span");
        main.className = "placesonar-main";
        main.textContent = comma < 0 ? label : label.slice(0, comma);
        option.append(main, comma < 0 ? "" : label.slice(comma));
        if (s.housenumber_unverified) {
          const note = document.createElement("span");
          note.className = "placesonar-unverified";
          note.textContent = texts.unverified;
          option.append(" ", note);
        }
      });
      credit.hidden = options.attribution === false;
      credit.replaceChildren(osm);
      if (suggestions.some((s) => s.source === "ban")) credit.append(` · ${texts.ban || "Base Adresse Nationale"}`);
      popup.hidden = false;
      input.setAttribute("aria-expanded", "true");
      setActive(-1);
      list.scrollTop = 0;
      place();
    }

    // Under the field, whatever the positioned ancestor. Set through the CSSOM, which a
    // strict Content-Security-Policy allows, unlike style attributes.
    function place() {
      if (popup.hidden) return;
      box.style.left = box.style.top = "0";
      const from = box.getBoundingClientRect();
      const to = input.getBoundingClientRect();
      box.style.left = `${to.left - from.left}px`;
      box.style.top = `${to.bottom - from.top}px`;
      box.style.width = `${to.width}px`;
    }

    function close() {
      popup.hidden = true;
      input.setAttribute("aria-expanded", "false");
      setActive(-1);
    }

    function setActive(index) {
      active = index;
      Array.from(list.children).forEach((option, i) => option.setAttribute("aria-selected", String(i === index)));
      if (index < 0) return input.removeAttribute("aria-activedescendant");
      input.setAttribute("aria-activedescendant", `${id}-${index}`);
      list.children[index].scrollIntoView({ block: "nearest" });
    }

    function pick(s) {
      cancel();
      close();
      shownText = shownUrl = "";
      filling = true;
      try {
        const keys = Object.keys(VALUES).filter((key) => fields[key]);
        if (!keys.some((key) => find(fields[key]) === input)) write(input, String(s.label), [String(s.label)]);
        for (const key of keys) {
          const el = find(fields[key]); // looked up now: a new country may have rebuilt the form
          if (!el) {
            console.warn(`PlaceSonar: field "${key}" not found: ${fields[key]}`);
            continue;
          }
          const value = String(VALUES[key](s) ?? "");
          write(el, value, key.startsWith("country") ? [s.countrycode, s.country].map(String) : [value]);
        }
      } finally {
        filling = false;
      }
      status.textContent = texts.filled + (s.housenumber_unverified ? `, ${texts.unverified}` : "");
      options.onSelect?.(s);
    }

    // ---- Events
    function onInput() {
      // Ignored: our own writes, and a browser that fills in the whole form.
      if (filling || !input.matches(":focus")) return;
      cancel();
      status.textContent = "";
      setActive(-1);
      const q = input.value.trim();
      const length = Array.from(q).length;
      if (length < minChars || length > MAX_LENGTH) return close();
      // The list stays while its query is being completed; it says nothing of another one.
      if (!q.startsWith(shownText)) close();
      if (!popup.hidden && requestUrl(q) === shownUrl) return;
      timer = setTimeout(search, delay, q);
    }

    function onArrow(event, down) {
      if (event.shiftKey || event.ctrlKey || event.metaKey) return;
      const q = input.value.trim();
      if (popup.hidden) {
        if (q.length < minChars || q.length > MAX_LENGTH) return;
        event.preventDefault();
        if (!suggestions.length || requestUrl(q) !== shownUrl) return void search(q);
        open();
        if (event.altKey) return;
      }
      event.preventDefault();
      const last = suggestions.length - 1;
      if (down) setActive(active < last ? active + 1 : 0);
      else setActive(active > 0 ? active - 1 : last);
    }

    function onKeydown(event) {
      if (event.isComposing) return; // the key belongs to the input method
      const chosen = popup.hidden ? undefined : suggestions[active];
      switch (event.key) {
        case "ArrowDown":
        case "ArrowUp":
          onArrow(event, event.key === "ArrowDown");
          break;
        case "Enter":
          if (!chosen) return; // the form is sent as usual
          event.preventDefault();
          pick(chosen);
          break;
        case "Tab":
          if (chosen) pick(chosen); // and the focus moves on
          break;
        case "Escape":
          cancel();
          if (popup.hidden) return;
          event.preventDefault(); // or it would also close the dialog around the form
          event.stopPropagation();
          close();
          break;
        case "ArrowLeft":
        case "ArrowRight":
        case "Home":
        case "End":
          setActive(-1); // back to the text
      }
    }

    const listeners = new AbortController();
    const on = (target, type, handler) => target.addEventListener(type, handler, { signal: listeners.signal });
    on(input, "input", onInput);
    on(input, "keydown", onKeydown);
    on(input, "blur", () => { cancel(); close(); });
    on(popup, "mousedown", (event) => event.preventDefault()); // the field keeps the focus
    on(list, "click", (event) => {
      const option = event.target.closest(".placesonar-option");
      if (option) pick(suggestions[Array.from(list.children).indexOf(option)]);
    });
    on(window, "resize", place);

    const widget = {
      destroy() {
        cancel();
        listeners.abort();
        box.remove();
        input.removeAttribute("aria-activedescendant");
        for (const [name, value] of before) {
          if (value === null) input.removeAttribute(name);
          else input.setAttribute(name, value);
        }
        attached.delete(input);
      },
    };
    attached.set(input, widget);
    return widget;
  }

  globalThis.PlaceSonar = { attach };
})();
