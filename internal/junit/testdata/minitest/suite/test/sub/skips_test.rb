require "minitest/autorun"

class SkipsTest < Minitest::Test
  def test_passes
    assert true
  end

  def test_is_skipped
    skip "example"
  end
end
