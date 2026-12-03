describe("skips", () => {
  it("passes", () => {
    expect(true).to.equal(true);
  });

  it.skip("is skipped", () => {});
});
