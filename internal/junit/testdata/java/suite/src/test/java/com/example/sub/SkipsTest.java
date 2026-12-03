package com.example.sub;

import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Disabled;
import org.junit.jupiter.api.Test;

class SkipsTest {
  @Test
  void passes() {
    assertTrue(true);
  }

  @Disabled("skipped on purpose")
  @Test
  void isSkipped() {}
}
