// Only the Go parent reads this pipe. The SDK must never write a key to its default store.
const { Cursor } = require(process.argv[1]);

async function login() {
  const { apiKey, apiKeyExpiresAtMs } = await Cursor.auth.login({
    apiKeyName: "SuperPlane",
    openBrowser: false,
    store: null,
    onLoginUrl: (loginUrl) => process.stdout.write(JSON.stringify({ loginUrl }) + "\n"),
  });
  process.stdout.write(JSON.stringify({ apiKey, apiKeyExpiresAtMs }) + "\n", () => process.exit(0));
}

login().catch(() => process.exit(1));
