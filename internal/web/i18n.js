// The text of the page in the chosen language. The page has a JSON block
// with the id "pd-i18n" before this script. The server fills it with two
// catalogs: "en", the source, and "cat", the chosen
// language. tr() looks a key up in "cat", then in "en". The HTML keeps the
// English text too, so the page reads well if the block is empty.
(function () {
  "use strict";
  var data = {};
  try { data = JSON.parse(document.getElementById("pd-i18n").textContent) || {}; } catch (e) {}
  var en = data.en || {};
  var cat = data.cat || {};
  var lang = data.lang || "en";
  var rules, enRules = new Intl.PluralRules("en");
  try { rules = new Intl.PluralRules(lang); } catch (e) { rules = enRules; }
  var has = Object.prototype.hasOwnProperty;

  // locale is the locale for dates and numbers. It is the first language
  // of the browser with the same base language as the page, so an
  // English page in an Australian browser writes 10/12/2026, not
  // 12/10/2026. Simplified Chinese takes only a Simplified locale. With
  // no match, the locale is the language of the page.
  function sameLanguage(tag) {
    var t = String(tag || "").toLowerCase(), base = lang.split("-")[0].toLowerCase();
    if (t.split("-")[0] !== base) return false;
    if (base === "zh") return t === "zh" || /^zh-(hans|cn|sg)\b/.test(t);
    return true;
  }
  var locale = lang;
  var browserTags = (navigator.languages && navigator.languages.length) ? navigator.languages : [navigator.language];
  for (var i = 0; i < browserTags.length; i++) {
    if (sameLanguage(browserTags[i])) { locale = browserTags[i]; break; }
  }
  try { new Intl.DateTimeFormat(locale); } catch (e) { locale = lang; }

  // pick finds the text for key. A number in vars.count picks the plural
  // form: "key.one", "key.few", "key.many" or "key.other", by the rules
  // of the language. A missing key gives the key itself, so the gap is
  // easy to see.
  function pick(key, vars) {
    var s;
    if (vars && typeof vars.count === "number") {
      var form = key + "." + rules.select(vars.count);
      if (has.call(cat, form)) s = cat[form];
      else if (has.call(cat, key + ".other")) s = cat[key + ".other"];
      else if (has.call(en, key + "." + enRules.select(vars.count))) s = en[key + "." + enRules.select(vars.count)];
      else if (has.call(en, key + ".other")) s = en[key + ".other"];
    }
    if (s === undefined) s = has.call(cat, key) ? cat[key] : has.call(en, key) ? en[key] : key;
    return s;
  }

  // In a right-to-left language, each value goes between the Unicode
  // isolate marks FSI and PDI. A VM name or a path in Latin letters then
  // keeps its own order, and does not move the words around it.
  var rtl = data.dir === "rtl";
  function fill(s, vars, conv) {
    if (!vars) return s;
    return s.replace(/\{(\w+)\}/g, function (m, k) {
      if (!has.call(vars, k)) return m;
      var v = conv(k, vars[k]);
      return rtl && !/_html$/.test(k) ? "\u2068" + v + "\u2069" : v;
    });
  }

  function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }

  // val writes one value. Only {count} gets the number format of the
  // language: other numbers can be ports or IDs, where "5,900" is wrong.
  // The caller formats other quantities with num().
  function val(k, v) {
    return k === "count" && typeof v === "number" ? num(v) : String(v);
  }

  // tr gives the text for key as plain text. vars fills the {name}
  // placeholders.
  function tr(key, vars) {
    return fill(pick(key, vars), vars, val);
  }

  // trh gives the text for key as HTML: it escapes the text and the
  // values. A value whose name ends in "_html" is markup that the caller
  // made safe, and goes in as it is.
  function trh(key, vars) {
    return fill(esc(pick(key, vars)), vars, function (k, v) {
      if (/_html$/.test(k)) return String(v);
      return esc(val(k, v));
    });
  }

  var numFmt;
  try { numFmt = new Intl.NumberFormat(locale, { maximumFractionDigits: 2 }); } catch (e) { numFmt = new Intl.NumberFormat("en"); }
  function num(n) { return numFmt.format(n); }

  // applyI18n puts the text of the chosen language into the static HTML
  // under root. data-i18n sets the text, data-i18n-html sets markup from
  // the catalog (the catalogs are part of the program, not user data),
  // and the other attributes set the attribute of the same name.
  var ATTRS = [["data-i18n-title", "title"], ["data-i18n-placeholder", "placeholder"],
    ["data-i18n-aria", "aria-label"], ["data-i18n-label", "label"]];
  function applyI18n(root) {
    if (lang === "en") return;
    root.querySelectorAll("[data-i18n]").forEach(function (el) {
      el.textContent = tr(el.getAttribute("data-i18n"));
    });
    root.querySelectorAll("[data-i18n-html]").forEach(function (el) {
      el.innerHTML = tr(el.getAttribute("data-i18n-html"));
    });
    ATTRS.forEach(function (pair) {
      root.querySelectorAll("[" + pair[0] + "]").forEach(function (el) {
        el.setAttribute(pair[1], tr(el.getAttribute(pair[0])));
      });
    });
  }

  // serverText translates a message from the server. The server sends
  // its own messages in English. A catalog key that starts with "srv."
  // and has the same English text gives the translation. Other text, for
  // example an error from the TrueNAS middleware, stays as it is.
  var srvKeys = null;
  function serverText(s) {
    if (lang === "en" || typeof s !== "string") return s;
    if (!srvKeys) {
      srvKeys = {};
      Object.keys(en).forEach(function (k) {
        if (k.indexOf("srv.") === 0) srvKeys[en[k]] = k;
      });
    }
    var t = s.trim();
    return has.call(srvKeys, t) ? tr(srvKeys[t]) : s;
  }

  // setLanguage saves the choice in a cookie, because the server reads
  // it to send the right catalog. Then it loads the page again.
  function setLanguage(code) {
    document.cookie = "pademelon_lang=" + encodeURIComponent(code) + "; path=/; max-age=31536000; SameSite=Lax";
    location.reload();
  }

  window.tr = tr;
  window.trh = trh;
  window.serverText = serverText;
  window.num = num;
  window.applyI18n = applyI18n;
  window.I18N = {
    lang: lang,
    locale: locale,
    dir: data.dir || "ltr",
    languages: data.languages || [{ code: "en", name: "English" }],
    setLanguage: setLanguage
  };
})();
