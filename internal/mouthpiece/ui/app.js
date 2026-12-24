"use strict";

const $ = (id) => document.getElementById(id);
const endpoint = new URL("../v1/speak", window.location.href);
const messages = {
  unauthorized: "The access token is missing or invalid.",
  too_large: "That text is too long.",
  no_speech: "There is nothing to say in that text.",
  busy: "Mouthpiece is busy. Please try again shortly.",
};
let url = null;

function showStatus(message, error = false) {
  $("status").textContent = message;
  $("status").hidden = !message;
  $("status").toggleAttribute("data-error", error);
}

$("speech").addEventListener("submit", async (event) => {
  event.preventDefault();
  const headers = {"Content-Type": "application/json"};
  const token = $("token")?.value.trim();
  if (token) headers.Authorization = "Bearer " + token;
  $("submit").disabled = true;
  $("result").hidden = true;
  $("preview").pause();
  showStatus("Making the speech…");
  try {
    const response = await fetch(endpoint, {
      method: "POST", headers, cache: "no-store", redirect: "error",
      body: JSON.stringify({text: $("text").value, language: $("language").value, voice: $("voice").value, format: "wav"}),
    });
    if (!response.ok) {
      const problem = await response.json().catch(() => null);
      showStatus(messages[problem?.error?.code] ?? "Speech failed (HTTP " + response.status + ").", true);
      return;
    }
    if (url) URL.revokeObjectURL(url);
    url = URL.createObjectURL(await response.blob());
    $("preview").src = url;
    $("details").textContent = Number(response.headers.get("Mouthpiece-Duration")).toFixed(1) +
      " s of audio, made in " + response.headers.get("Mouthpiece-Elapsed-Ms") + " ms";
    $("result").hidden = false;
    showStatus("");
    $("preview").play().catch(() => {});
  } catch {
    showStatus("Couldn’t reach Mouthpiece. Check your connection and try again.", true);
  } finally {
    $("submit").disabled = false;
  }
});
