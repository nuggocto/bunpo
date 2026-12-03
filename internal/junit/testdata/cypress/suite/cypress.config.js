const fs = require("node:fs");
const { defineConfig } = require("cypress");

const bunpo = process.env.BUNPO_TESTS_FILE
  ? fs
      .readFileSync(process.env.BUNPO_TESTS_FILE, "utf8")
      .split(/\r?\n/)
      .filter(Boolean)
      .map((file) => file.replace(/[*?[\]{}()!+@\\]/g, "\\$&"))
  : undefined;

const bunpoTimes = [];

module.exports = defineConfig({
  e2e: {
    ...(bunpo && { specPattern: bunpo }),
    setupNodeEvents(on) {
      on("before:run", () => {
        bunpoTimes.length = 0;
        fs.rmSync("bunpo-times.txt", { force: true });
      });
      on("after:spec", (spec, results) => {
        const failed =
          !results || results.error || results.stats?.failures > 0;
        const ms = Math.max(0, Math.round(results?.stats?.duration ?? 0));
        bunpoTimes.push(`${spec.relative} ${failed ? "-" : ms}`);
      });
      on("after:run", () => {
        fs.writeFileSync(
          "bunpo-times.txt",
          bunpoTimes.length ? bunpoTimes.join("\n") + "\n" : "",
        );
      });
    },
  },
});
