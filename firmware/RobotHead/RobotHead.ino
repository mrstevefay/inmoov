// Robot Head firmware for InMoov head (Arduino Uno / Nano / Mega 2560)
//
// Deliberately dumb: the PC app decides which servo is on which pin and how
// far it may travel. This sketch just attaches servos and glides them
// smoothly to a target.
//
// Serial, 115200 baud, one command per line:
//   ?                  -> replies "INMOOV-HEAD 1 <BOARD>"
//   A <i> <pin> <deg>  attach servo slot i (0-7) to pin, starting at deg
//   M <i> <deg> <spd>  move slot i to deg at spd degrees/second (0 = at once)
//   D <i>              detach (relax) slot i
//   X                  detach (relax) everything
//   S                  print the state of every slot (diagnostics)

#include <Servo.h>

#if defined(__AVR_ATmega2560__) || defined(__AVR_ATmega1280__)
#define BOARD "MEGA"
#define MAX_PIN 53
#else
#define BOARD "UNO"
#define MAX_PIN 19
#endif

#define NSERVO 8

Servo sv[NSERVO];
bool active[NSERVO];
uint8_t pinOf[NSERVO];
float cur[NSERVO], tgt[NSERVO], spd[NSERVO];

char buf[40];
uint8_t len = 0;
unsigned long lastTick = 0;

static void hello() {
  Serial.print(F("INMOOV-HEAD 1 "));
  Serial.println(F(BOARD));
}

static float clampDeg(float d) {
  if (d < 0) return 0;
  if (d > 180) return 180;
  return d;
}

static void out(uint8_t i) {
  // same mapping Servo.write() uses, but with sub-degree resolution
  sv[i].writeMicroseconds(544 + (int)(cur[i] * (2400.0 - 544.0) / 180.0 + 0.5));
}

static void relax(uint8_t i) {
  if (active[i]) sv[i].detach();
  active[i] = false;
}

static void dump() {
  for (uint8_t i = 0; i < NSERVO; i++) {
    if (!active[i]) continue;
    Serial.print(F("S "));
    Serial.print(i);
    Serial.print(' ');
    Serial.print(pinOf[i]);
    Serial.print(' ');
    Serial.print(cur[i], 1);
    Serial.print(' ');
    Serial.println(tgt[i], 1);
  }
  Serial.println(F("S end"));
}

static void handle(char *line) {
  char *cmd = strtok(line, " ");
  if (!cmd) return;
  char *a1 = strtok(NULL, " ");
  char *a2 = strtok(NULL, " ");
  char *a3 = strtok(NULL, " ");
  char c = cmd[0];

  if (c == '?') { hello(); return; }
  if (c == 'S') { dump(); return; }
  if (c == 'X') { for (uint8_t i = 0; i < NSERVO; i++) relax(i); return; }

  if (!a1) return;
  int i = atoi(a1);
  if (i < 0 || i >= NSERVO) return;

  if (c == 'D') { relax(i); return; }

  if (c == 'A' && a2 && a3) {
    int pin = atoi(a2);
    if (pin < 2 || pin > MAX_PIN) return;   // 0 and 1 are the USB serial pins
    relax(i);
    cur[i] = tgt[i] = clampDeg(atof(a3));
    spd[i] = 0;
    pinOf[i] = pin;
    sv[i].attach(pin);
    out(i);
    active[i] = true;
    return;
  }

  if (c == 'M' && a2 && active[i]) {
    tgt[i] = clampDeg(atof(a2));
    spd[i] = a3 ? atof(a3) : 0;
    return;
  }
}

static void tick() {
  unsigned long now = millis();
  unsigned long el = now - lastTick;
  if (el < 20) return;
  lastTick = now;
  float dt = el / 1000.0;
  for (uint8_t i = 0; i < NSERVO; i++) {
    if (!active[i] || cur[i] == tgt[i]) continue;
    float d = tgt[i] - cur[i];
    float step = spd[i] * dt;
    if (spd[i] <= 0 || fabs(d) <= step) cur[i] = tgt[i];
    else cur[i] += (d > 0 ? step : -step);
    out(i);
  }
}

#ifdef SELFTEST
static void run(const char *s) {
  char tmp[40];
  strncpy(tmp, s, sizeof(tmp) - 1);
  tmp[sizeof(tmp) - 1] = 0;
  handle(tmp);
}
static void spin(unsigned ms) {
  unsigned long t = millis();
  while (millis() - t < ms) tick();
}
static void selftest() {
  run("A 0 9 10");
  run("A 1 13 90.5");
  run("A 2 1 90");      // refused: serial pin
  run("A 9 5 90");      // refused: bad slot
  run("M 3 50 0");      // ignored: not attached
  dump();               // expect 0@10, 1@90.5
  run("M 0 25 0");
  run("M 1 150 100");
  spin(60);
  dump();               // expect 0@25, 1 a few degrees past 90.5
  spin(1000);
  dump();               // expect 1@150
  run("M 1 999 0");
  spin(60);
  dump();               // expect 1@180 (clamped)
  run("D 0");
  dump();               // expect only 1
  run("X");
  dump();               // expect none
  Serial.println(F("SELFTEST DONE"));
}
#endif

void setup() {
  Serial.begin(115200);
  hello();
#ifdef SELFTEST
  selftest();
#endif
}

void loop() {
  while (Serial.available()) {
    char c = Serial.read();
    if (c == '\n' || c == '\r') {
      if (len) { buf[len] = 0; handle(buf); len = 0; }
    } else if (len < sizeof(buf) - 1) {
      buf[len++] = c;
    } else {
      len = 0; // overlong garbage: drop it
    }
  }
  tick();
}
