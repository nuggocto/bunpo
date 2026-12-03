import { expect, test } from "bun:test";

test("passes", () => {
  expect(true).toBe(true);
});

test.skip("skipped", () => {});
