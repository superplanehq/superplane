const fs = require("node:fs");
const path = require("node:path");
const secret = "cursor-fixture-private-credential";

exports.Cursor = { auth: { login: async (options) => {
  if (options.store !== null || options.openBrowser !== false) throw Error(secret);
  fs.appendFileSync(path.join(__dirname, "calls"), "1\n");
  const call = fs.readFileSync(path.join(__dirname, "calls"), "utf8").trim().split("\n").length;
  const mode = fs.existsSync(path.join(__dirname, "mode"))
    ? fs.readFileSync(path.join(__dirname, "mode"), "utf8") : "pending";
  // Provider noise must never reach API logs or client errors.
  console.log(secret);
  console.error(secret);
  fs.writeFileSync(path.join(__dirname, `home-${call}`), process.env.HOME);
  if (mode === "malformed") { fs.writeSync(3, secret); process.exit(1); }
  if (mode === "oversized") { fs.writeSync(3, "x".repeat(70 << 10)); process.exit(1); }
  if (mode !== "no-url") options.onLoginUrl(mode === "bad-url" ? "http://cursor.com/login" : "https://cursor.com/login?fixture=1");
  if (mode === "repeated-url") options.onLoginUrl("https://cursor.com/login?fixture=2");
  if (mode === "failure") throw Error(secret);
  if (mode === "expired") return { apiKey: secret, apiKeyExpiresAtMs: Date.now() - 1000 };
  return new Promise((resolve, reject) => {
    const timer = setInterval(() => {
      const result = path.join(__dirname, `result-${call}`);
      if (!fs.existsSync(result)) return;
      clearInterval(timer);
      if (fs.readFileSync(result, "utf8") === "failure") { reject(Error(secret)); return; }
      resolve({ apiKey: secret, apiKeyExpiresAtMs: Date.now() + 3600000 });
    }, 20);
  });
} } };
