// Prototype helper: ?theme=dark|light and ?brand=ember|fernhill|ashworth switch the token set,
// so every screen can be reviewed in both themes and under different company colours.
(function () {
  var q = new URLSearchParams(location.search), d = document.documentElement;
  d.dataset.theme = q.get("theme") || localStorage.getItem("ef-theme") || "light";
  var b = q.get("brand"); if (b) d.dataset.brand = b;
  document.addEventListener("DOMContentLoaded", function () {
    if (d.dataset.theme === "dark") document.querySelectorAll("img[data-dark-src]").forEach(function (i) { i.src = i.dataset.darkSrc; });
    var m = document.querySelector(".topbar__menu"), sb = document.getElementById("sidebar");
    if (m && sb) m.addEventListener("click", function () { var o = sb.classList.toggle("is-open"); m.setAttribute("aria-expanded", String(o)); });
    document.querySelectorAll("a[href$='.html']").forEach(function (a) {
      var u = new URL(a.getAttribute("href"), location.href); q.forEach(function (v, k) { u.searchParams.set(k, v); });
      a.setAttribute("href", u.pathname.split("/").pop() + u.search);
    });
  });
})();
