using Xunit;

namespace Sample;

public class FastTests
{
    [Fact(DisplayName = "adds two numbers")]
    public void Adds()
    {
        Assert.Equal(2, 1 + 1);
    }

    [Theory]
    [InlineData("hi", "HI")]
    public void Upcases(string input, string expected)
    {
        Assert.Equal(expected, input.ToUpperInvariant());
    }
}
