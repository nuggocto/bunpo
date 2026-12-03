<?php
declare(strict_types=1);

use PHPUnit\Framework\TestCase;

final class SkipsTest extends TestCase
{
    public function testPasses(): void
    {
        $this->assertTrue(true);
    }

    public function testIsSkipped(): void
    {
        $this->markTestSkipped('skipped on purpose');
    }
}
