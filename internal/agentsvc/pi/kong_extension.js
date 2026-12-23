// Kong starts Pi with this file when the project is on another computer. Pi has
// no other way to be given tool servers for one session.
export default function (pi) {
  if (typeof pi.registerMcpServer !== "function") {
    throw new Error("Update Pi. This version cannot run commands on the project's computer.");
  }
  for (const [name, config] of Object.entries(JSON.parse(process.env.KONG_PI_SERVERS))) {
    try {
      pi.registerMcpServer(name, config);
    } catch (error) {
      console.error(`Kong could not connect the tool server "${name}": ${error.message}`);
    }
  }
}
