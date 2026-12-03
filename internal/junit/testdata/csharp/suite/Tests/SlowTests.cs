using Xunit;

namespace Sample;

public class SlowTests
{
    [Fact]
    public void Waits()
    {
        Thread.Sleep(150);
        Assert.True(true);
    }
}
