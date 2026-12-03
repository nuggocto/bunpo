import { test } from "bun:test";

test("waits", async () => {
  await new Promise((resolve) => setTimeout(resolve, 150));
});
