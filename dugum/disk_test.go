package dugum

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"vektordeposu/vektor"
)

func ornekVektor(tohum byte) []byte {
	b := make([]byte, vektor.Bayt)
	for i := range b {
		b[i] = tohum + byte(i)
	}
	return b
}

func TestDiskDepoKaydetGetirVeIdempotent(t *testing.T) {
	klasor := t.TempDir()
	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatalf("AcDiskDepo: %v", err)
	}
	defer d.Kapat()

	v1 := ornekVektor(1)
	v2 := ornekVektor(2)

	if err := d.Kaydet(10, "Birinci cümle.", v1); err != nil {
		t.Fatalf("Kaydet(10): %v", err)
	}
	if err := d.Kaydet(20, "İkinci cümle.", v2); err != nil {
		t.Fatalf("Kaydet(20): %v", err)
	}

	boy1, _ := os.Stat(filepath.Join(klasor, "metin.dat"))
	vboy1, _ := os.Stat(filepath.Join(klasor, "vektor.dat"))

	// Aynı id ikinci kez geldiğinde dosya boyutları artmamalıdır (idempotent).
	if err := d.Kaydet(10, "Farklı metin yazılmamalı.", v2); err != nil {
		t.Fatalf("Kaydet tekrar(10): %v", err)
	}

	boy2, _ := os.Stat(filepath.Join(klasor, "metin.dat"))
	vboy2, _ := os.Stat(filepath.Join(klasor, "vektor.dat"))
	if boy1.Size() != boy2.Size() || vboy1.Size() != vboy2.Size() {
		t.Fatalf("idempotent başarısız: metin %d→%d, vektor %d→%d",
			boy1.Size(), boy2.Size(), vboy1.Size(), vboy2.Size())
	}

	if d.Sayi() != 2 {
		t.Fatalf("Sayi = %d, beklenen 2", d.Sayi())
	}
	m, ok, err := d.Getir(10)
	if err != nil || !ok || m != "Birinci cümle." {
		t.Fatalf("Getir(10) = (%q, %v, %v)", m, ok, err)
	}
	if _, ok, err := d.Getir(999); err != nil || ok {
		t.Fatalf("Getir(999) = (_, %v, %v), beklenen false", ok, err)
	}

	// Kapatıp yeniden açıldığında veriler korunmalıdır.
	if err := d.Kapat(); err != nil {
		t.Fatalf("Kapat: %v", err)
	}
	d2, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatalf("AcDiskDepo yeniden: %v", err)
	}
	defer d2.Kapat()

	if d2.Sayi() != 2 {
		t.Fatalf("yeniden açılışta Sayi = %d, beklenen 2", d2.Sayi())
	}
	if m, ok, err := d2.Getir(20); err != nil || !ok || m != "İkinci cümle." {
		t.Fatalf("yeniden açılışta Getir(20) = (%q, %v, %v)", m, ok, err)
	}
}

func TestDiskDepoYarimKayitKurtarma(t *testing.T) {
	klasor := t.TempDir()
	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatalf("AcDiskDepo: %v", err)
	}
	if err := d.Kaydet(1, "Sağlam kayıt.", ornekVektor(3)); err != nil {
		t.Fatalf("Kaydet: %v", err)
	}
	d.Kapat()

	metinYol := filepath.Join(klasor, "metin.dat")
	vektorYol := filepath.Join(klasor, "vektor.dat")
	saglamMetin, _ := os.Stat(metinYol)
	saglamVektor, _ := os.Stat(vektorYol)

	// İki dosyanın sonuna kill -9 anındaki yarım baytları ekle.
	mf, _ := os.OpenFile(metinYol, os.O_WRONLY|os.O_APPEND, 0)
	mf.Write([]byte{1, 2, 3, 4, 5, 6, 7, 8, 50, 0, 0, 0, 0xaa, 0xbb, 0xcc, 0xdd, 'x', 'y'})
	mf.Close()

	vf, _ := os.OpenFile(vektorYol, os.O_WRONLY|os.O_APPEND, 0)
	vf.Write(make([]byte, 300))
	vf.Close()

	d2, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatalf("AcDiskDepo kurtarma: %v", err)
	}
	defer d2.Kapat()

	sonraMetin, _ := os.Stat(metinYol)
	sonraVektor, _ := os.Stat(vektorYol)
	if sonraMetin.Size() != saglamMetin.Size() {
		t.Fatalf("metin.dat kesilmedi: %d != %d", sonraMetin.Size(), saglamMetin.Size())
	}
	if sonraVektor.Size() != saglamVektor.Size() {
		t.Fatalf("vektor.dat kesilmedi: %d != %d", sonraVektor.Size(), saglamVektor.Size())
	}
	if d2.Sayi() != 1 {
		t.Fatalf("Sayi = %d, beklenen 1", d2.Sayi())
	}
}

func TestDiskDepoIkiDosyaEsitleme(t *testing.T) {
	klasor := t.TempDir()
	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatalf("AcDiskDepo: %v", err)
	}
	if err := d.Kaydet(1, "Tamamlanmış kayıt.", ornekVektor(4)); err != nil {
		t.Fatalf("Kaydet(1): %v", err)
	}
	if err := d.Kaydet(2, "Vektörü yazılmadan ölecek kayıt.", ornekVektor(5)); err != nil {
		t.Fatalf("Kaydet(2): %v", err)
	}
	d.Kapat()

	// vektor.dat'tan son 1544 baytı silerek "metin.dat yazıldı, vektor.dat yazılamadı"
	// çökme anını simüle et.
	vektorYol := filepath.Join(klasor, "vektor.dat")
	if err := os.Truncate(vektorYol, vektorKayitBayt); err != nil {
		t.Fatalf("Truncate vektor: %v", err)
	}

	d2, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatalf("AcDiskDepo esitleme: %v", err)
	}
	defer d2.Kapat()

	if d2.Sayi() != 1 {
		t.Fatalf("Sayi = %d, beklenen 1", d2.Sayi())
	}
	if _, ok, _ := d2.Getir(2); ok {
		t.Fatalf("vektörü olmayan id=2 açılışta geçerli sayılmamalıydı")
	}

	// Aynı id=2 tekrar geldiğinde eksiksiz kaydedilebilmelidir.
	if err := d2.Kaydet(2, "Vektörü yazılmadan ölecek kayıt.", ornekVektor(5)); err != nil {
		t.Fatalf("Kaydet(2) tekrar: %v", err)
	}
	if d2.Sayi() != 2 {
		t.Fatalf("Sayi = %d, beklenen 2", d2.Sayi())
	}
}

func TestDiskDepoEszamanli(t *testing.T) {
	klasor := t.TempDir()
	d, err := AcDiskDepo(klasor)
	if err != nil {
		t.Fatalf("AcDiskDepo: %v", err)
	}
	defer d.Kapat()

	v := ornekVektor(7)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				id := uint64(g*10 + i + 1)
				if err := d.Kaydet(id, "Eşzamanlı cümle.", v); err != nil {
					t.Errorf("Kaydet(%d): %v", id, err)
				}
				if _, _, err := d.Getir(id); err != nil {
					t.Errorf("Getir(%d): %v", id, err)
				}
			}
		}(g)
	}
	wg.Wait()

	if d.Sayi() != 80 {
		t.Fatalf("Sayi = %d, beklenen 80", d.Sayi())
	}
}
