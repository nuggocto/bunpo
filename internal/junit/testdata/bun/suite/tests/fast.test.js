import { expect, test } from "bun:test";

test("one", () => {
  expect(1 + 1).toBe(2);
});

test("two", () => {
  expect("a".toUpperCase()).toBe("A");
});
