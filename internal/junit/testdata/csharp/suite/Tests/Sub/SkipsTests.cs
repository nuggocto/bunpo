using Xunit;

namespace Sample.Sub;

public class SkipsTests
{
    [Fact]
    public void Passes()
    {
        Assert.True(true);
    }

    [Fact(Skip = "skipped on purpose")]
    public void IsSkipped()
    {
    }
}
