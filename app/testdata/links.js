const { app, shell } = require("electron");
const fs = require("fs");

shell.openExternal = async (url) => fs.appendFileSync(process.env.KK_TEST_LINKS, `system ${url}\n`);
app.getApplicationInfoForProtocol = async () => ({ path: process.env.KK_TEST_BROWSER });
