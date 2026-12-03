using Xunit;

namespace Sample.Sub;

public class FailsTests
{
    [Fact]
    public void Passes()
    {
        Assert.True(true);
    }

    [Fact]
    public void Fails()
    {
        Assert.Equal(2, 1);
    }
}
