const { contextBridge, ipcRenderer } = require("electron");

// The page reaches the app the way it reached the app's earlier shells, so the web client asks for one thing only.
contextBridge.exposeInMainWorld("webkit", { messageHandlers: { kk: { postMessage: (message) => ipcRenderer.send("kk", message) } } });
