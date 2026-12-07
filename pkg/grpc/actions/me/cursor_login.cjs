// FD 3 is a private pipe to the API. Raw SDK output is discarded by the parent.
const fs = require("node:fs");
const { Cursor } = require(process.argv[1]);

function send(value) {
  fs.writeSync(3, JSON.stringify(value) + "\n");
}

async function login() {
  let sentLoginURL = false;
  const { apiKey, apiKeyExpiresAtMs } = await Cursor.auth.login({
    apiKeyName: "SuperPlane",
    openBrowser: false,
    store: null,
    onLoginUrl: (loginUrl) => {
      if (sentLoginURL) return;
      sentLoginURL = true;
      send({ loginUrl });
    },
  });
  send({ apiKey, apiKeyExpiresAtMs });
}

login().then(() => process.exit(0)).catch(() => process.exit(1));
