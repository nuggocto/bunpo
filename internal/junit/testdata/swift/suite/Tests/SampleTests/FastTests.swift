import Testing

@Suite struct FastTests {
    @Test func one() {
        #expect(1 + 1 == 2)
    }

    @Test func two() {
        #expect("a".uppercased() == "A")
    }
}
