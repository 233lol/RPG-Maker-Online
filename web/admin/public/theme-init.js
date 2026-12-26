(function () {
  try {
    var theme = localStorage.getItem("rmo_theme") === "light" ? "light" : "dark";
    var root = document.documentElement;
    root.dataset.theme = theme;
    root.classList.toggle("dark", theme === "dark");
    root.style.colorScheme = theme;
    if (theme === "light") {
      var meta = document.querySelector('meta[name="theme-color"]');
      if (meta) meta.setAttribute("content", "#f2f4fb");
    }
    if (localStorage.getItem("rmo_locale") === "en") root.lang = "en";
  } catch (e) {}
})();
