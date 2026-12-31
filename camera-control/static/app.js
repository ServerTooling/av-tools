"use strict";
const $ = (id) => document.getElementById(id);
const PORTS = { "visca-tcp": 5678, "visca-udp": 1259, "visca-sony": 52381 };
const KEYS = { ArrowLeft: "left", ArrowRight: "right", ArrowUp: "up", ArrowDown: "down", "+": "in", "=": "in", "-": "out" };

let status = { cameras: [null, null, null, null], live: 0 };
let connected = true;
let quit = false;
let picked = 0; // the camera being controlled, which need not be the live one
const pictures = [null, null, null, null];

async function api(method, path, body) {
  let response;
  try {
    response = await fetch("/api/" + path, {
      method,
      headers: body ? { "Content-Type": "application/json" } : {},
      body: body && JSON.stringify(body),
      signal: AbortSignal.timeout(30000),
    });
  } catch {
    throw new Error("Can't reach the camera control app");
  }
  const data = await response.json();
  if (!response.ok) throw new Error(data.error);
  return data;
}

function showProblem(error) { $("problem").textContent = error ? error.message : ""; }
async function attempt(action) {
  try { await action(); showProblem(); } catch (e) { showProblem(e); }
}
const camera = (action, body, method = "POST", n = picked) => api(method, `cameras/${n + 1}/${action}`, body);

// ---- Pictures and status

const thumbs = pictures.map((_, i) => {
  const button = document.createElement("button");
  const img = document.createElement("img");
  const name = document.createElement("b");
  const live = document.createElement("span");
  img.alt = "";
  live.className = "live";
  live.textContent = "On air";
  button.append(img, name, live);
  button.onclick = () => status.cameras[i] ? pick(i) : openSettings(i);
  $("thumbs").append(button);
  return { button, img, name, live };
});

async function pullPictures(i) {
  for (;;) {
    const started = performance.now();
    if (status.cameras[i]?.online && connected && !document.hidden) {
      try {
        const response = await fetch(`/api/cameras/${i + 1}/preview.jpg`, { signal: AbortSignal.timeout(3000) });
        if (response.ok) {
          const old = pictures[i];
          pictures[i] = URL.createObjectURL(await response.blob());
          thumbs[i].img.src = pictures[i];
          if (i === picked) $("view").src = pictures[i];
          if (old) setTimeout(() => URL.revokeObjectURL(old), 1000);
        }
      } catch { /* the status check reports lost connections */ }
    }
    await new Promise((r) => setTimeout(r, Math.max(20, 100 - (performance.now() - started))));
  }
}

function draw() {
  status.cameras.forEach((c, i) => {
    const t = thumbs[i];
    const live = !!c && i === status.live;
    t.button.className = "thumb" + (c ? "" : " empty") + (c && i === picked ? " picked" : "");
    t.img.hidden = !c?.online || !connected;
    t.name.textContent = c ? `${i + 1}  ${c.name}${c.online ? "" : " (no picture)"}` : "Add camera";
    t.live.hidden = !live;
    t.button.setAttribute("aria-label", c ? `Control ${c.name}${live ? ", on air" : ""}` : `Add camera ${i + 1}`);
  });
  const c = status.cameras[picked];
  const live = !!c && picked === status.live;
  const showing = connected && !!c?.online;
  $("view").hidden = !showing;
  $("view-live").hidden = !live;
  $("view-message").textContent = quit ? "Camera control has quit. Open it again from your apps."
    : !connected ? "Lost contact with the camera control app. Trying again."
    : !c ? "Choose Add camera to set up your first camera."
    : !c.online ? "No picture from this camera." + (c.error ? ` ${c.error}` : " Connecting.") : "";
  $("view-name").textContent = c ? c.name : "No camera";
  $("go-live").textContent = live ? "On air" : "Put on air";
  $("go-live").disabled = live || !showing;
  for (const b of document.querySelectorAll(".controls button, .controls input")) b.disabled = !c || !connected;
  drawShots();
  drawOutputs();
}

function drawOutputs() {
  if (!status.settings) return;
  const buttons = { youtube: ["youtube", "YouTube"], "zoom-camera": ["zoom", "Zoom camera"] };
  const problems = [];
  for (const [id, [key, label]] of Object.entries(buttons)) {
    const o = status[key];
    $(id).textContent = !o.on ? `Start ${label}` : o.running ? `Stop ${label}` : `${label} connecting`;
    $(id).className = !o.on ? "" : o.running ? "on" : "waiting";
    $(id).disabled = !connected;
    if (o.on && o.error) problems.push(`${label}: ${o.error}`);
  }
  if (status.obs.on && status.obs.error) problems.push(`OBS: ${status.obs.error}`);
  const source = status.settings.sound.source;
  if (source && status.sound.error) problems.push(`Sound: ${status.sound.error}`);
  if (!source && (status.youtube.on || status.zoom.on)) problems.push("No sound is being sent. Choose the mixer in Settings.");
  $("sound-label").textContent = source ? "Sound" : "No sound source";
  $("meter").hidden = !source;
  $("open-check").hidden = !source;
  $("open-check").disabled = !connected;
  $("meter").value = Math.max(0, 1 + Math.log10(status.sound.level || 1e-9) / 2.5); // decibels, as on the mixer
  const u = status.update;
  $("update").hidden = !u.next;
  $("update").disabled = u.working || !connected;
  $("update").textContent = u.working ? "Updating" : `Update to ${u.next}`;
  $("version").textContent = updateNote ? updateNote : u.version ? `Version ${u.version}` : "Test build";
  if (u.error) problems.push(u.error);
  if (startProblem && Object.keys(buttons).every((id) => id !== startProblem.id || !status[buttons[id][0]].on)) problems.push(startProblem.text);
  const text = connected ? problems.join("  ") : "";
  if ($("alert").textContent !== text) $("alert").textContent = text; // so it is read out only once
}

let startProblem = null;
let updateNote = "";
async function toggle(id, key, stopQuestion, startQuestion) {
  const on = status[key].on;
  const question = on ? stopQuestion : startQuestion;
  if (question && !confirm(question)) return;
  startProblem = null;
  $(id).disabled = true;
  try { await api("POST", `${key}/${on ? "stop" : "start"}`); } catch (e) { startProblem = { id, text: e.message }; }
  refresh();
}
$("youtube").onclick = () => toggle("youtube", "youtube", "Stop streaming to YouTube?",
  "Start streaming to YouTube? This sends your live camera and sound to your channel, where people may be able to watch right away.");
$("zoom-camera").onclick = () => toggle("zoom-camera", "zoom", "Stop the camera and sound that Zoom is using?");

async function refresh() {
  if (quit) return;
  try {
    const next = await api("GET", "status");
    if (status.update && next.update.version !== status.update.version) location.reload(); // it was updated
    status = next;
    connected = true;
  } catch { connected = false; }
  draw();
}

function pick(i) {
  halt();
  picked = i;
  if (pictures[i]) $("view").src = pictures[i]; else $("view").removeAttribute("src");
  setEditing(false);
  showProblem();
  draw();
  readZoom();
}

$("go-live").onclick = () => attempt(async () => { await camera("live"); await refresh(); });

// ---- Movement
// Only one request is ever in flight, and the newest speeds go next. That keeps a "stop"
// from overtaking the "move" before it. Repeats tell the app that someone is still holding on.

const held = new Set(); // keys and zoom buttons held down
let stick = { pan: 0, tilt: 0 };
let wanted = { n: 0, pan: 0, tilt: 0, zoom: 0 };
let queued = null, sending = false, repeat = null;

const moving = (m) => m.pan || m.tilt || m.zoom;

function updateMotion() {
  const top = $("speed").value / 100;
  const axis = (plus, minus) => held.has(plus) - held.has(minus);
  const round = (v) => Math.round(v * 20) / 20;
  const next = {
    n: picked,
    pan: round((stick.pan || axis("right", "left")) * top),
    tilt: round((stick.tilt || axis("up", "down")) * top),
    zoom: round(axis("in", "out") * top),
  };
  if (JSON.stringify(next) === JSON.stringify(wanted)) return;
  const zoomStopped = wanted.zoom && !next.zoom;
  wanted = next;
  clearInterval(repeat);
  if (moving(next)) repeat = setInterval(() => sendMotion(wanted), 400);
  sendMotion(next).then(() => { if (zoomStopped) readZoom(); });
}

let sender = Promise.resolve();
function sendMotion(m) {
  queued = m;
  if (!sending) {
    sending = true;
    sender = (async () => {
      while (queued) {
        const { n, ...speeds } = queued;
        queued = null;
        await attempt(() => camera("move", speeds, "POST", n));
      }
      sending = false;
    })();
  }
  return sender;
}

function halt() {
  held.clear();
  stick = { pan: 0, tilt: 0 };
  $("stick").style.transform = "";
  updateMotion();
}

const pad = $("pad");
function aim(e) {
  const box = pad.getBoundingClientRect();
  const reach = box.width / 2 - 30;
  let x = e.clientX - box.left - box.width / 2;
  let y = e.clientY - box.top - box.height / 2;
  const far = Math.hypot(x, y);
  if (far > reach) { x *= reach / far; y *= reach / far; }
  $("stick").style.transform = `translate(${x}px, ${y}px)`;
  const ease = (v) => Math.abs(v) < 0.15 ? 0 : v * Math.abs(v); // still in the middle, gentle near it
  stick = { pan: ease(x / reach), tilt: ease(-y / reach) };
  updateMotion();
}
pad.onpointerdown = (e) => { if (status.cameras[picked]) { pad.setPointerCapture(e.pointerId); aim(e); } };
pad.onpointermove = (e) => { if (pad.hasPointerCapture(e.pointerId)) aim(e); };
pad.onlostpointercapture = halt;

for (const [id, name] of [["zoom-in", "in"], ["zoom-out", "out"]]) {
  const button = $(id);
  const release = () => { held.delete(name); updateMotion(); };
  button.onpointerdown = (e) => { button.setPointerCapture(e.pointerId); held.add(name); updateMotion(); };
  button.onlostpointercapture = release;
  button.onkeydown = (e) => { if (e.key === " " || e.key === "Enter") { e.preventDefault(); held.add(name); updateMotion(); } };
  button.onkeyup = release;
  button.oncontextmenu = (e) => e.preventDefault(); // a long press on a tablet
}

document.addEventListener("keydown", (e) => {
  if (document.querySelector("dialog[open]") || e.ctrlKey || e.metaKey || e.altKey || e.target.matches("input")) return;
  if (KEYS[e.key]) {
    e.preventDefault();
    if (status.cameras[picked]) { held.add(KEYS[e.key]); updateMotion(); }
  } else if (/^[1-4]$/.test(e.key) && status.cameras[e.key - 1]) pick(e.key - 1);
});
document.addEventListener("keyup", (e) => { if (held.delete(KEYS[e.key])) updateMotion(); });
window.addEventListener("blur", halt);
document.addEventListener("visibilitychange", () => { if (document.hidden) halt(); });

// ---- Zoom level, speed and saved shots

function showZoom(level) {
  $("zoom").value = Math.round(level * 100);
  $("zoom-value").textContent = `${$("zoom").value}%`;
}
async function readZoom() {
  const n = picked;
  if (!status.cameras[n]) return;
  try {
    const { level } = await camera("zoom", null, "GET", n);
    if (n === picked) showZoom(level);
  } catch { /* some cameras don't report it, and the slider still works */ }
}
$("zoom").oninput = () => { $("zoom-value").textContent = `${$("zoom").value}%`; };
$("zoom").onchange = () => attempt(() => camera("zoom", { level: $("zoom").value / 100 }));
$("speed").oninput = () => { $("speed-value").textContent = `${$("speed").value}%`; };

const shotForm = $("shot-form");
let editingShots = false;
let shotNumber = 0; // the shot being renamed, or 0 when saving a new one
let shotCamera = 0;
const shotNames = () => status.cameras[picked]?.shots || [];

function drawShots() {
  const names = shotNames();
  const used = names.some(Boolean);
  const buttons = names.map((name, i) => name && [name, i + 1]).filter(Boolean);
  const drawn = JSON.stringify([picked, buttons]);
  if ($("shots").dataset.drawn !== drawn) {
    $("shots").dataset.drawn = drawn;
    $("shots").replaceChildren(...buttons.map(([name, number]) => {
      const b = document.createElement("button");
      b.textContent = name;
      b.onclick = () => editingShots ? openShot(number) : recallShot(number);
      return b;
    }));
  }
  $("edit-shots").hidden = !used;
  $("shots-hint").textContent = !status.cameras[picked] ? "" : !used ? "Aim the camera, then save the shot with a name."
    : editingShots ? "Choose a shot to rename or delete." : "";
}
const recallShot = (number) => attempt(async () => {
  await camera(`shots/${number}/recall`);
  setTimeout(readZoom, 2500); // give the camera time to get there
});

function setEditing(on) {
  editingShots = on;
  $("edit-shots").setAttribute("aria-pressed", on);
  $("edit-shots").textContent = on ? "Done" : "Edit";
  document.body.classList.toggle("editing", on);
  closeShot();
  drawShots();
}
$("edit-shots").onclick = () => setEditing(!editingShots);

function openShot(number) {
  shotNumber = number;
  shotCamera = picked;
  shotForm.shot.value = number ? shotNames()[number - 1] : "";
  $("shot-label").textContent = number ? "Rename this shot" : "Name this shot";
  $("delete-shot").hidden = !number;
  shotForm.querySelector(".form-problem").textContent = "";
  shotForm.hidden = false;
  $("new-shot").hidden = true;
  shotForm.shot.focus();
}
function closeShot() {
  shotForm.hidden = true;
  $("new-shot").hidden = false;
}
$("new-shot").onclick = () => { setEditing(false); openShot(0); };
$("cancel-shot").onclick = closeShot;
shotForm.onkeydown = (e) => { if (e.key === "Escape") closeShot(); };
shotForm.onsubmit = async (e) => {
  e.preventDefault();
  const problem = shotForm.querySelector(".form-problem");
  const names = shotNames();
  const name = shotForm.shot.value.trim();
  const same = names.findIndex((n) => n && n.toLowerCase() === name.toLowerCase()) + 1;
  let number = shotNumber;
  if (number && same && same !== number) { problem.textContent = "Another shot already has that name."; return; }
  if (!number && same && !confirm(`Replace the saved shot "${names[same - 1]}" with this one?`)) return;
  if (!number) number = same || names.indexOf("") + 1;
  if (!number) { problem.textContent = `All ${names.length} shots are used. Delete one, or use its name to replace it.`; return; }
  const position = !shotNumber;
  if (await submit(shotForm, () => camera(`shots/${number}`, { name, position }, "PUT", shotCamera))) closeShot();
};
$("delete-shot").onclick = async () => {
  if (!confirm(`Delete the saved shot "${shotNames()[shotNumber - 1]}"?`)) return;
  if (await submit(shotForm, () => camera(`shots/${shotNumber}`, { name: "" }, "PUT", shotCamera))) closeShot();
};
$("home").onclick = () => attempt(async () => { await camera("home"); setTimeout(readZoom, 2500); });
$("autofocus").onclick = () => attempt(() => camera("autofocus"));

// ---- Settings

let slot = 0, finding = false;
const cameraForm = $("camera-form"), outputForm = $("output-form");

function openSettings(i = picked) {
  halt();
  updateNote = "";
  fillOutputs();
  editSlot(i);
  $("settings").showModal();
}
function editSlot(i) {
  slot = i;
  const c = status.cameras[i];
  $("slots").replaceChildren(...status.cameras.map((cam, n) => {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = cam ? cam.name : `Camera ${n + 1}`;
    b.setAttribute("aria-pressed", n === i);
    b.onclick = () => editSlot(n);
    return b;
  }));
  for (const key of ["name", "host", "url", "username"]) cameraForm[key].value = c ? c[key] : "";
  cameraForm.password.value = "";
  cameraForm.password.placeholder = c && c.username ? "Leave blank to keep" : "";
  cameraForm.protocol.value = c ? c.protocol : "visca-tcp";
  cameraForm.port.value = (c && c.port) || "";
  cameraForm.port.placeholder = PORTS[cameraForm.protocol.value];
  $("remove").disabled = !c;
  cameraForm.querySelector(".form-problem").textContent = "";
}
cameraForm.protocol.onchange = () => {
  cameraForm.port.value = "";
  cameraForm.port.placeholder = PORTS[cameraForm.protocol.value];
};
async function fillOutputs() {
  const { sound, youtubeUrl, zoomDevice, obs } = status.settings;
  outputForm.youtubeUrl.value = youtubeUrl;
  outputForm.zoomDevice.value = zoomDevice;
  outputForm.obs.value = obs;
  outputForm.key.value = "";
  outputForm.key.placeholder = status.hasKey ? "Leave blank to keep the saved key" : "";
  outputForm.left.value = sound.left || 1;
  outputForm.right.value = sound.right || 2;
  outputForm.delay.value = sound.delay;
  const problem = outputForm.querySelector(".form-problem");
  problem.textContent = "";
  let sources = [];
  try { sources = await api("GET", "sources"); } catch (e) { problem.textContent = e.message; }
  if (sound.source && !sources.some((s) => s.name === sound.source)) {
    sources.push({ name: sound.source, label: "Saved source (not connected)", channels: sound.channels });
  }
  const option = (label, value, channels) => {
    const o = new Option(label, value, false, value === sound.source);
    o.dataset.channels = channels;
    return o;
  };
  outputForm.source.replaceChildren(option("No sound", "", 0),
    ...sources.map((s) => option(`${s.label} (${s.channels} channels)`, s.name, s.channels)));
}

// ---- Finding cameras

async function search() { // null means another search is still running
  if (finding) return null;
  finding = true;
  try { return await api("POST", "discover"); } finally { finding = false; }
}

async function findCameras() {
  $("find").disabled = true;
  $("find-result").textContent = "Looking for cameras on this network.";
  $("found").replaceChildren();
  try {
    let cameras;
    while (!(cameras = await search())) await new Promise((r) => setTimeout(r, 300));
    $("find-result").textContent = cameras.length ? "Sign in to a camera to add it."
      : "No new cameras found. Check that this computer is on the same network as the cameras, or enter one below.";
    $("found").append(...cameras.map(foundRow));
    announce([]);
  } catch (e) { $("find-result").textContent = e.message; }
  $("find").disabled = false;
}

function foundRow(cam) {
  const row = document.createElement("li");
  row.innerHTML = `<b></b><div class="pair"><input aria-label="Username" placeholder="Username" autocomplete="off">
    <input aria-label="Password" placeholder="Password" type="password" autocomplete="new-password"></div>
    <button type="button" class="primary">Sign in and add</button><p class="form-problem" role="alert"></p>`;
  const [username, password] = row.querySelectorAll("input");
  const button = row.querySelector("button"), problem = row.querySelector("p");
  row.querySelector("b").textContent = `${cam.name}  ${cam.host}`;
  button.onclick = async () => {
    problem.textContent = "";
    const free = status.cameras[slot] ? status.cameras.indexOf(null) : slot;
    if (free < 0) { problem.textContent = "All 4 places are taken. Remove a camera first."; return; }
    button.disabled = true;
    button.textContent = "Signing in";
    const login = { username: username.value, password: password.value };
    try {
      const found = await api("POST", "lookup", { host: cam.host, address: cam.address, ...login });
      const body = { name: cam.name.slice(0, 40), host: cam.host, url: found.url, port: 0, protocol: found.protocol || "visca-tcp", ...login };
      await api("PUT", `cameras/${free + 1}`, body);
      await refresh();
      editSlot(free);
      pick(free);
      row.remove();
      $("find-result").textContent = `Added ${cam.name}. ` + (found.protocol ? "You can rename it below."
        : "Its video is set up, but it didn't answer VISCA controls. Turn on VISCA over IP in the camera's own settings, if it has it.");
    } catch (e) { problem.textContent = e.message; }
    button.disabled = false;
    button.textContent = "Sign in and add";
  };
  for (const input of [username, password]) {
    input.onkeydown = (e) => { if (e.key === "Enter") { e.preventDefault(); button.click(); } };
  }
  return row;
}

function announce(cameras) {
  $("new-camera").hidden = !cameras.length;
  $("new-camera").textContent = cameras.length > 1 ? `${cameras.length} new cameras found` : "New camera found";
}
async function watchForCameras() {
  if (document.hidden || document.querySelector("dialog[open]") || !status.cameras.includes(null)) return;
  try { announce(await search() || []); } catch { /* the status check reports lost connections */ }
}
$("find").onclick = findCameras;
$("new-camera").onclick = () => { openSettings(Math.max(0, status.cameras.indexOf(null))); findCameras(); };

async function submit(form, action) {
  const problem = form.querySelector(".form-problem");
  problem.textContent = "";
  try { await action(); await refresh(); return true; } catch (e) { problem.textContent = e.message; }
}
cameraForm.onsubmit = async (e) => {
  e.preventDefault();
  const { name, host, url, protocol, port, username, password } = cameraForm;
  const body = { name: name.value, host: host.value, url: url.value, protocol: protocol.value, port: Number(port.value),
    username: username.value, password: password.value };
  if (await submit(cameraForm, () => api("PUT", `cameras/${slot + 1}`, body))) { editSlot(slot); pick(slot); }
};
$("remove").onclick = async () => {
  if (await submit(cameraForm, () => api("DELETE", `cameras/${slot + 1}`))) editSlot(slot);
};
outputForm.onsubmit = async (e) => {
  e.preventDefault();
  const f = outputForm;
  const body = {
    youtubeUrl: f.youtubeUrl.value, youtubeKey: f.key.value, zoomDevice: f.zoomDevice.value, obs: f.obs.value,
    sound: {
      source: f.source.value, channels: Number(f.source.selectedOptions[0]?.dataset.channels || 0),
      left: Number(f.left.value), right: Number(f.right.value), delay: Number(f.delay.value),
    },
  };
  if (await submit(f, () => api("PUT", "outputs", body))) $("settings").close();
};
$("open-settings").onclick = () => openSettings();
$("close-settings").onclick = () => $("settings").close();

// ---- Setting the sound delay by ear
// A clip is recorded without the delay and played back afterwards, because people in the room
// hear the real sound first. The delay is added here, so moving the slider is heard at once.

const CLIP_SECONDS = 8;
const checkForm = $("check-form"), clip = $("clip");
let delayer = null, recording = null;

function showDelay() {
  const ms = Number(checkForm.delay.value);
  $("delay-value").textContent = `${ms} ms`;
  if (delayer) delayer.delayTime.value = ms / 1000;
}
checkForm.delay.oninput = showDelay;

$("open-check").onclick = () => {
  halt();
  checkForm.delay.value = status.settings.sound.delay;
  showDelay();
  checkForm.querySelector(".form-problem").textContent = "";
  $("record").textContent = `Record ${CLIP_SECONDS} seconds`;
  $("check").showModal();
};

$("record").onclick = async () => {
  const problem = checkForm.querySelector(".form-problem");
  problem.textContent = "";
  clip.pause();
  clip.hidden = true;
  if (!delayer) { // needs a click first, or the browser keeps it silent
    const context = new AudioContext();
    delayer = context.createDelay(2);
    context.createMediaElementSource(clip).connect(delayer).connect(context.destination);
    showDelay();
  }
  recording = new AbortController();
  const { signal } = recording;
  $("record").disabled = true;
  let left = CLIP_SECONDS;
  const count = () => { $("record").textContent = left > 0 ? `Recording. Clap now. ${left--}` : "Getting the clip ready"; };
  count();
  const timer = setInterval(count, 1000);
  try {
    const response = await fetch("/api/clip", { method: "POST", signal });
    if (!response.ok) throw new Error((await response.json()).error);
    URL.revokeObjectURL(clip.src);
    clip.src = URL.createObjectURL(await response.blob());
    clip.hidden = false;
    const { mixer } = await api("GET", "speakers");
    if (!signal.aborted && (!mixer || confirm("This computer plays its sound through the mixer, so the clip could be heard in the room or go back into the stream. Play it anyway?"))) await clip.play();
  } catch (e) { if (!signal.aborted) problem.textContent = e instanceof TypeError ? "Can't reach the camera control app" : e.message; }
  clearInterval(timer);
  $("record").disabled = false;
  $("record").textContent = "Record again";
};

checkForm.onsubmit = async (e) => {
  e.preventDefault();
  if (await submit(checkForm, () => api("PUT", "delay", { delay: Number(checkForm.delay.value) }))) $("check").close();
};
$("close-check").onclick = () => $("check").close();
$("check").onclose = () => { recording?.abort(); clip.pause(); clip.hidden = true; };

$("update").onclick = async () => {
  if (!confirm(`Install version ${status.update.next}? The app restarts, and this computer asks for your password.`)) return;
  await attempt(() => api("POST", "update"));
  refresh();
};
$("check-update").onclick = async () => {
  $("version").textContent = "Checking for updates.";
  let text;
  try {
    await api("POST", "update/check");
    await refresh();
    text = status.update.next ? `Version ${status.update.next} is ready. Close this window and choose Update.` : "You have the newest version.";
  } catch (e) { text = e.message; }
  updateNote = text;
  drawOutputs();
};

$("quit").onclick = async () => {
  const streaming = status.youtube.on || status.zoom.on || status.obs.on;
  if (!confirm(streaming ? "Quit? This stops the video and sound that viewers are getting." : "Quit Camera control?")) return;
  try { await api("POST", "quit"); } catch (e) { outputForm.querySelector(".form-problem").textContent = e.message; return; }
  quit = true;
  connected = false;
  $("settings").close();
  draw();
};

(async () => {
  await refresh();
  picked = status.cameras[status.live] ? status.live : Math.max(0, status.cameras.findIndex(Boolean));
  draw();
  readZoom();
  pictures.forEach((_, i) => pullPictures(i));
  setInterval(refresh, 500);
  setInterval(watchForCameras, 30000);
  if (connected && !status.cameras.some(Boolean)) { openSettings(0); findCameras(); }
})();
