<?php
declare(strict_types=1);

use PHPUnit\Framework\TestCase;

final class FastTest extends TestCase
{
    public function testAdds(): void
    {
        $this->assertSame(2, 1 + 1);
    }

    public function testUpcases(): void
    {
        $this->assertSame('HI', strtoupper('hi'));
    }
}
