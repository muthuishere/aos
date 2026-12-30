// The popup of the toolbar icon: is this profile connected to aos, connect it
// now, connect only by hand, and its name.
const $ = (id) => document.getElementById(id);

function show(s) {
  const waiting = !s.connected && (s.connecting || s.next > 0);
  $("box").className = s.connected ? "on" : waiting ? "busy" : "";
  $("what").textContent = s.connected ? "Connected to aos" : waiting ? "Looking for aos" : "Not connected";
  const left = Math.max(0, Math.ceil((s.next - Date.now()) / 1000));
  $("why").textContent = s.connected ? "aos on this computer can use this profile."
    : waiting ? `aos is not running now. It starts with the first aos browser-ext command. ${s.connecting || !left ? "Trying..." : `Next try in ${left} s.`}`
    : "aos cannot use this profile until you connect it.";
  $("go").textContent = s.connected ? "Disconnect" : "Connect now";
  $("go").hidden = s.connected && !s.manual; // it would connect again by itself
  $("go").disabled = s.connecting;
  $("manual").checked = s.manual;
  $("scripts").hidden = s.allowed;
  if (document.activeElement !== $("name")) $("name").value = s.name;
}

async function tell(what, value) {
  const s = await chrome.runtime.sendMessage({ do: what, value });
  if (s) show(s);
}

$("go").onclick = () => tell($("go").textContent === "Disconnect" ? "disconnect" : "connect");
$("manual").onchange = (e) => tell("manual", e.target.checked);
$("name").onchange = (e) => { e.target.blur(); tell("name", e.target.value); };
$("scripts").querySelector("a").onclick = () => chrome.tabs.create({ url: `chrome://extensions/?id=${chrome.runtime.id}` });
tell("state");
setInterval(() => tell("state"), 1000);
