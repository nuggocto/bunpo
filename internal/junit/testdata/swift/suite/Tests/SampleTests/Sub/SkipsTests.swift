import Testing

@Suite struct SkipsTests {
    @Test func passes() {
        #expect(true)
    }

    @Test(.disabled("example")) func skipped() {}
}
