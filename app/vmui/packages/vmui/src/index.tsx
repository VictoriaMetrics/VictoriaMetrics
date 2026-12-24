import { render } from "preact/compat";
import "./constants/dayjsPlugins";
import App from "./App";
import reportWebVitals from "./reportWebVitals";
import "./styles/style.scss";

const chunkReloadKey = "vmui-chunk-reload-at";
window.addEventListener("vite:preloadError", (event) => {
  try {
    const lastReloadAt = Number(sessionStorage.getItem(chunkReloadKey));
    if (Date.now() - lastReloadAt < 10_000) return;
    sessionStorage.setItem(chunkReloadKey, String(Date.now()));
  } catch {
    return;
  }
  event.preventDefault();
  window.location.reload();
});

const root = document.getElementById("root");
if (root) render(<App/>, root);


// If you want to start measuring performance in your app, pass a function
// to log results (for example: reportWebVitals(console.log))
// or send to an analytics endpoint. Learn more: https://bit.ly/CRA-vitals
reportWebVitals();
