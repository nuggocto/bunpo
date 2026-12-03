require "minitest/autorun"

class FastTest < Minitest::Test
  def test_adds
    assert_equal 2, 1 + 1
  end

  def test_upcases
    assert_equal "A", "a".upcase
  end
end
