import "./index.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { About } from "./About";
import { App } from "./App";
import { ResultWindow } from "./ResultWindow";

// Hides the web view's own menu, with Reload and the like. Wails leaves it on in development builds.
addEventListener("contextmenu", (e) => e.preventDefault());

const params = new URLSearchParams(location.search);
createRoot(document.getElementById("root")!).render(<StrictMode>{params.has("about") ? <About /> : params.has("result") ? <ResultWindow params={params} /> : <App />}</StrictMode>);
