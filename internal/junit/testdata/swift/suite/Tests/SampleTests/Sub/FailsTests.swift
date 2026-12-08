import Testing

@Suite struct FailsTests {
    @Test func passes() {
        #expect(true)
    }

    @Test func fails() {
        #expect(1 == 2)
    }
}
