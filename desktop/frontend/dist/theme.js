"use strict";

(function () {
  const mq = window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;
  const apply = () => document.documentElement.setAttribute("data-theme", mq && mq.matches ? "dark" : "light");
  apply();
  if (mq && mq.addEventListener) mq.addEventListener("change", apply);
})();
