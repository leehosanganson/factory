// The fake agent's way through the model gateway's tunnel, for the agent
// sandbox's Docker integration test. It is a test fixture, not a product
// script, and calls no real provider: the gateway fixture routes every
// tunnel to its own fake provider.
//
// Usage: node tunnel.js HOST KEY. It opens a CONNECT tunnel to HOST:443
// through HTTPS_PROXY, authenticating with the proxy URL's user and
// password, speaks TLS to the far end without checking its certificate, and
// sends one request with KEY as the provider's key header. It prints the
// response body, or the proxy's status if the tunnel was refused.
"use strict";
const http = require("http");
const tls = require("tls");

const [host, key] = process.argv.slice(2);
const proxy = new URL(process.env.HTTPS_PROXY);
const credentials = decodeURIComponent(proxy.username) + ":" + decodeURIComponent(proxy.password);
const header = { "api.anthropic.com": "X-Api-Key: ", "generativelanguage.googleapis.com": "X-Goog-Api-Key: " }[host] ?? "Authorization: Bearer ";

const request = http.request({
  host: proxy.hostname,
  port: proxy.port,
  method: "CONNECT",
  path: host + ":443",
  headers: { "Proxy-Authorization": "Basic " + Buffer.from(credentials).toString("base64") },
});
request.on("connect", (response, socket) => {
  if (response.statusCode !== 200) {
    process.stdout.write(JSON.stringify({ proxy_status: response.statusCode }));
    socket.destroy();
    return;
  }
  const conn = tls.connect({ socket, servername: host, rejectUnauthorized: false }, () => {
    conn.write("POST /v1/messages HTTP/1.1\r\nHost: " + host + "\r\n" + header + key + "\r\nContent-Type: application/json\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}");
  });
  let data = "";
  conn.on("data", (chunk) => { data += chunk; });
  conn.on("end", () => { process.stdout.write(data.slice(data.indexOf("\r\n\r\n") + 4).trim()); });
});
request.on("error", (err) => {
  process.stderr.write("tunnel: " + err.message + "\n");
  process.exit(1);
});
request.end();
