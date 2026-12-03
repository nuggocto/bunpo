require "minitest/autorun"

class FailsTest < Minitest::Test
  def test_passes
    assert true
  end

  def test_fails
    assert_equal 2, 1
  end
end
