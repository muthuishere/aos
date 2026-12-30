// The popup of the toolbar icon, also shown as a page when the extension was just
// loaded: is this browser connected to aos, connect it now, connect only by hand,
// and its name.
const $ = (id) => document.getElementById(id);

let typed = false; // a name that is not saved yet
let saved = false;

function show(s) {
  const waiting = !s.connected && (s.connecting || s.next > 0);
  $("box").className = s.connected ? "on" : waiting ? "busy" : "";
  $("what").textContent = s.connected ? "Connected to aos" : waiting ? "Looking for aos" : "Not connected";
  const left = Math.max(0, Math.ceil((s.next - Date.now()) / 1000));
  $("why").textContent = s.connected ? "aos on this computer can use this browser."
    : waiting ? `aos is not running now. It starts with the first aos browser-ext command. ${s.connecting || !left ? "Trying..." : `Next try in ${left} s.`}`
    : "aos cannot use this browser until you connect it.";
  $("go").textContent = s.connected ? "Disconnect" : "Connect now";
  $("go").hidden = s.connected && !s.manual; // it would connect again by itself
  $("go").disabled = s.connecting;
  $("manual").checked = s.manual;
  $("scripts").hidden = s.allowed;
  if (!typed) $("name").value = s.name;
  $("save").disabled = !typed;
  const note = saved ? `Saved as ${s.name}.` : `In commands: --name=${s.name}`;
  if ($("saved").textContent !== note) $("saved").textContent = note;
}

async function tell(what, value) {
  const s = await chrome.runtime.sendMessage({ do: what, value });
  if (s) show(s);
}

$("go").onclick = () => tell($("go").textContent === "Disconnect" ? "disconnect" : "connect");
$("manual").onchange = (e) => tell("manual", e.target.checked);
$("name").oninput = () => { typed = true; saved = false; $("save").disabled = false; };
$("rename").onsubmit = async (e) => {
  e.preventDefault();
  if (!typed) return;
  typed = false;
  saved = true;
  await tell("name", $("name").value); // empty: back to the first one
};
$("scripts").querySelector("a").onclick = () => chrome.tabs.create({ url: `chrome://extensions/?id=${chrome.runtime.id}` });
tell("state");
setInterval(() => tell("state"), 1000);
