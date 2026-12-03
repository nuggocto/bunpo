package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Nested;
import org.junit.jupiter.api.Test;

class FastTest {
  @Test
  void adds() {
    assertEquals(2, 1 + 1);
  }

  @Nested
  class Inner {
    @Test
    void upcases() {
      assertEquals("HI", "hi".toUpperCase());
    }
  }
}
