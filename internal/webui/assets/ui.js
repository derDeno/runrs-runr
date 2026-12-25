const root = document.documentElement;
const notification = document.querySelector("#notification");
const notificationMessage = notification.querySelector("[data-message]");
const dismiss = notification.querySelector("button");
let dismissTimer;
function hideNotification() {
  clearTimeout(dismissTimer);
  notification.hidden = true;
}
function scheduleDismissal() {
  clearTimeout(dismissTimer);
  if (!notification.hidden && !notification.matches(":hover, :focus-within")) {
    dismissTimer = setTimeout(hideNotification, notification.dataset.status === "error" ? 12000 : 6000);
  }
}
function showNotification(message, failed = false) {
  notification.dataset.status = failed ? "error" : "success";
  notificationMessage.setAttribute("role", failed ? "alert" : "status");
  notification.hidden = false;
  notificationMessage.textContent = message;
  scheduleDismissal();
}
dismiss.hidden = false;
dismiss.addEventListener("click", hideNotification);
for (const event of ["pointerenter", "focusin"]) {
  notification.addEventListener(event, () => clearTimeout(dismissTimer));
}
for (const event of ["pointerleave", "focusout"]) {
  notification.addEventListener(event, () => requestAnimationFrame(scheduleDismissal));
}
if (!notification.hidden) {
  const url = new URL(location.href);
  if (url.searchParams.has("notice")) {
    url.searchParams.delete("notice");
    history.replaceState(history.state, "", url);
  }
  scheduleDismissal();
}

// Preferences only affect this browser. The controller reads the cookies on the next request.
function remember(key, value) {
  const preference = `rr_${key}=${value}`;
  document.cookie = `${preference}; Path=/; Max-Age=31536000; SameSite=Lax`;
  return document.cookie.split("; ").includes(preference);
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
    if (!remember(key, select.value)) {
      select.value = key === "lang" ? root.lang : root.dataset.theme;
      showNotification(notification.dataset.preferenceError, true);
      return;
    }
    if (key === "lang") {
      // Navigate with GET, even when viewing the result of a form submission.
      const url = new URL(location.href);
      url.searchParams.set("notice", "saved");
      location.assign(url);
    } else {
      root.dataset.theme = select.value;
      for (const other of document.querySelectorAll('[data-pref="theme"]')) other.value = select.value;
      showNotification(notification.dataset.saved);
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
