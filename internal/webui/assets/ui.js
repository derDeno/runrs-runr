// Preferences only affect this browser. The controller reads the cookies on the next request.
const root = document.documentElement;
function remember(key, value) {
  document.cookie = `rr_${key}=${value}; Path=/; Max-Age=31536000; SameSite=Lax`;
}
let editing = false;
document.addEventListener("input", event => {
  if (event.target.form?.method === "post") editing = true;
});
for (const select of document.querySelectorAll("[data-pref]")) {
  select.addEventListener("change", () => {
    const key = select.dataset.pref;
    if (key === "lang" && editing && !confirm(root.dataset.discard)) {
      select.value = root.lang;
      return;
    }
    remember(key, select.value);
    if (key === "lang") {
      // Navigate with GET, even when viewing the result of a form submission.
      location.assign(location.pathname + location.search);
    } else {
      root.dataset.theme = select.value;
      for (const other of document.querySelectorAll('[data-pref="theme"]')) other.value = select.value;
    }
  });
}
for (const button of document.querySelectorAll("[data-reveal]")) {
  button.hidden = false;
  button.addEventListener("click", () => {
    const input = button.previousElementSibling;
    const reveal = input.type === "password";
    input.type = reveal ? "text" : "password";
    button.setAttribute("aria-pressed", String(reveal));
  });
}
const menu = document.querySelector("#menu");
if (menu) {
  menu.addEventListener("click", () => {
    const open = root.classList.toggle("menu-open");
    menu.setAttribute("aria-expanded", String(open));
  });
  document.addEventListener("keydown", event => {
    if (event.key === "Escape" && root.classList.contains("menu-open")) {
      menu.click();
      menu.focus();
    }
  });
}

document.addEventListener("submit", event => {
  const message = event.submitter?.dataset.confirm;
  if (message && !confirm(message)) event.preventDefault();
});

// Match the supported profiles in updateHost. Disabled fields are omitted on submit.
const platform = document.querySelector('#edit select[name="platform"]');
if (platform) {
  const form = platform.form;
  const profiles = form.querySelectorAll('[name="profiles"]');
  const accounts = form.querySelector("details");
  const docker = form.elements.docker;
  const general = form.querySelector('[name="profiles"][value="general"]');
  function showCompatibleProfiles() {
    const mac = platform.value === "darwin-arm64";
    for (const profile of profiles) {
      profile.disabled = mac !== (profile.value === "macos") ||
        (profile.value === "android" && platform.value !== "linux-amd64");
      if (profile.value === "macos") profile.checked = mac;
    }
    docker.disabled = mac || !general.checked;
    accounts.hidden = !mac;
    accounts.open = mac;
  }
  platform.addEventListener("change", showCompatibleProfiles);
  general.addEventListener("change", showCompatibleProfiles);
  showCompatibleProfiles();
}
