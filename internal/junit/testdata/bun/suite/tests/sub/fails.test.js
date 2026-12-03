import { expect, test } from "bun:test";

test("passes", () => {
  expect(true).toBe(true);
});

test("fails", () => {
  expect(1).toBe(2);
});
