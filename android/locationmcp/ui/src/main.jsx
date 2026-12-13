import { createRoot } from "react-dom/client";
import App from "./App.jsx";
if (__UI_LEVEL__ >= 2) document.body.classList.add("v2");
createRoot(document.getElementById("root")).render(<App />);
