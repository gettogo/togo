import Testing

struct WorkflowFailureTests {
    @Test func theAppJobReportsABrokenUnitTest() {
        Issue.record("Intentional failure to verify the app test job")
    }
}
