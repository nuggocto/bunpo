import 'package:test/test.dart';

void main() {
  setUpAll(() {});

  test('adds', () {
    expect(1 + 1, equals(2));
  });

  test('upcases', () {
    expect('hi'.toUpperCase(), equals('HI'));
  });
}
