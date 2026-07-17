document.addEventListener("click", function (e) {
  var btn = e.target.closest(".js-delete");
  if (!btn || btn.getAttribute("aria-disabled") === "true") return;
  e.preventDefault();

  var msg = btn.getAttribute("data-confirm") || "Xóa?";
  if (!confirm(msg)) return;

  var url = btn.getAttribute("data-url");
  var next = btn.getAttribute("data-next");
  btn.setAttribute("aria-disabled", "true");

  fetch(url, { method: "POST" })
    .then(function (res) {
      if (res.redirected) {
        location.href = res.url;
        return;
      }
      if (!res.ok) throw new Error("HTTP " + res.status);
      if (next) {
        location.href = next;
        return;
      }
      var row = btn.closest("tr");
      if (row) row.remove();
    })
    .catch(function (err) {
      alert("Xóa thất bại: " + err.message);
      btn.removeAttribute("aria-disabled");
    });
});
