package dugum

// ★★★ BU DOSYA SİZİN YAZACAĞINIZ KISIMDIR (Görev A: sistem çağrılarıyla diske yazma) ★★★
//
// DiskDepo, Depo arayüzünü (depo.go) diske yazarak gerçekleştirmektedir. Düğüm
// "-depo disk" parametresiyle (docker-compose.yml'de DEPO=disk) bu depoyu kullanmaktadır.
// Bütün ayrıntılar ödev dokümanının "Görev A" bölümündedir. Özet:
//
// DOSYALAR (veri klasöründe, ikisi de yalnızca sona ekleme ile yazılmaktadır):
//
//	metin.dat   [id: uint64][uzunluk: uint32][crc32: uint32][metin: uzunluk bayt]
//	vektor.dat  [id: uint64][384 × float32]            (sabit 1544 bayt)
//
//	Bütün sayılar little-endian'dır. crc32, metin baytlarının IEEE CRC32 değeridir.
//
// KAYDET (yazma sırası değiştirilmemelidir):
//
//  1. metin.dat sonuna ekleyiniz → fsync
//  2. vektor.dat sonuna ekleyiniz → fsync
//  3. Ancak bundan sonra nil döndürünüz.
//
//	Aynı id ikinci kez gelirse diske yazmadan nil döndürünüz.
//
// AÇILIŞ (kill -9 sonrası kurtarma):
//
//  1. metin.dat'ı baştan okuyunuz, her kaydın CRC'sini doğrulayınız ve bellekte
//     id → dosya ofseti haritasını kurunuz. Sondaki yarım ya da bozuk kaydı
//     ftruncate ile kesiniz.
//  2. vektor.dat boyutu 1544'ün katı değilse sondaki yarım kaydı kesiniz.
//     (metin.dat'ta olmayan id'lerin vektörleri ne olacak? Kurgulayınız.)
//  3. vektor.dat'ı mmap ile belleğe eşleyiniz.
//
// ARA:
//
//	mmap edilmiş vektor.dat üzerinde brute-force iç çarpım yapınız (vektor.IcCarpim,
//	vektor.EnIyiK hazırdır). Dosya büyüdükçe eşlemenin nasıl genişletileceğini
//	kurgulayınız ve README'de açıklayınız. Ara sürerken Kaydet gelebilmektedir.
//
// Kullanılabilecek paketler: os, syscall, golang.org/x/sys/unix, encoding/binary,
// hash/crc32, sync. Hazır veritabanı kütüphanesi kullanılamaz.

import (
	"encoding/binary" // LittleEndian
	"errors"          // New
	"hash/crc32"      // ChecksumIEEE
	"os"              // OpenFile, MkdirAll, File, O_*
	"path/filepath"   // Join
	"sync"            // RWMutex

	"vektordeposu/vektor" // Bayt, Sonuc
)

const (
	metinBaslikBayt = 16              // id (8) + uzunluk (4) + crc32 (4)
	vektorKayitBayt = 8 + vektor.Bayt // id (8) + 384*float32 (1536) = 1544
	maksMetinBayt   = 64 * 1024       // kurtarma sırasında bozuk başlık koruması
)

type DiskDepo struct {
	mu          sync.RWMutex
	klasor      string
	metinDosya  *os.File
	vektorDosya *os.File
	ofsetler    map[uint64]int64 // id → metin.dat içindeki başlangıç ofseti
	metinBoyut  int64            // metin.dat'ın geçerli bayt boyutu
}

type metinKayit struct {
	id    uint64
	ofset int64
	son   int64
}

// AcDiskDepo, klasördeki dosyaları açmakta (yoksa oluşturmakta), kurtarma
// adımlarını uygulamakta ve depoyu kullanıma hazırlamaktadır.
func AcDiskDepo(klasor string) (*DiskDepo, error) {
	if err := os.MkdirAll(klasor, 0o755); err != nil {
		return nil, err
	}

	metinYol := filepath.Join(klasor, "metin.dat")
	vektorYol := filepath.Join(klasor, "vektor.dat")

	metinYeni := dosyaYok(metinYol)
	vektorYeni := dosyaYok(vektorYol)

	mf, err := os.OpenFile(metinYol, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	vf, err := os.OpenFile(vektorYol, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		mf.Close()
		return nil, err
	}

	// Yeni dosya oluşturulduysa dosya adının klasör girdisi de kalıcı olmalıdır.
	if metinYeni || vektorYeni {
		if err := klasorSync(klasor); err != nil {
			mf.Close()
			vf.Close()
			return nil, err
		}
	}

	kayitlar, gecerliMetinBoy, err := kurtarMetin(mf)
	if err != nil {
		mf.Close()
		vf.Close()
		return nil, err
	}

	vektorIDler, gecerliVektorBoy, err := kurtarVektor(vf)
	if err != nil {
		mf.Close()
		vf.Close()
		return nil, err
	}

	// İki dosya senkronizasyonu: Kaydet sırasında önce metin.dat yazılıp fsync
	// edildikten sonra vektor.dat yazılamadan kill -9 geldiyse, vektörü olmayan
	// sondaki metin.dat kayıtları kesilerek iki dosya eşitlenir.
	vektorSet := make(map[uint64]struct{}, len(vektorIDler))
	for _, id := range vektorIDler {
		vektorSet[id] = struct{}{}
	}
	for len(kayitlar) > 0 {
		son := kayitlar[len(kayitlar)-1]
		if _, var_ := vektorSet[son.id]; var_ {
			break
		}
		kayitlar = kayitlar[:len(kayitlar)-1]
		gecerliMetinBoy = son.ofset
	}
	if err := kesVeSync(mf, gecerliMetinBoy); err != nil {
		mf.Close()
		vf.Close()
		return nil, err
	}

	ofsetler := make(map[uint64]int64, len(kayitlar))
	for _, k := range kayitlar {
		ofsetler[k.id] = k.ofset
	}

	// Ters yönde fazlalık varsa (metin.dat'ta karşılığı olmayan sondaki vektörler) kesilir.
	vektorAdet := len(vektorIDler)
	for vektorAdet > 0 {
		if _, var_ := ofsetler[vektorIDler[vektorAdet-1]]; var_ {
			break
		}
		vektorAdet--
	}
	if err := kesVeSync(vf, int64(vektorAdet)*vektorKayitBayt); err != nil {
		mf.Close()
		vf.Close()
		return nil, err
	}
	_ = gecerliVektorBoy

	return &DiskDepo{
		klasor:      klasor,
		metinDosya:  mf,
		vektorDosya: vf,
		ofsetler:    ofsetler,
		metinBoyut:  gecerliMetinBoy,
	}, nil
}

func dosyaYok(yol string) bool {
	_, err := os.Stat(yol)
	return os.IsNotExist(err)
}

func klasorSync(klasor string) error {
	d, err := os.Open(klasor)
	if err != nil {
		return err
	}
	err = d.Sync()
	if cerr := d.Close(); err == nil {
		err = cerr
	}
	return err
}

func kesVeSync(f *os.File, hedefBoy int64) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() == hedefBoy {
		return nil
	}
	if err := f.Truncate(hedefBoy); err != nil {
		return err
	}
	return f.Sync()
}

func kurtarMetin(mf *os.File) ([]metinKayit, int64, error) {
	st, err := mf.Stat()
	if err != nil {
		return nil, 0, err
	}
	boy := st.Size()
	var ofset int64
	var kayitlar []metinKayit
	baslik := make([]byte, metinBaslikBayt)

	for ofset < boy {
		if n, err := mf.ReadAt(baslik, ofset); err != nil || n != metinBaslikBayt {
			break
		}
		id := binary.LittleEndian.Uint64(baslik[0:8])
		uz := binary.LittleEndian.Uint32(baslik[8:12])
		crc := binary.LittleEndian.Uint32(baslik[12:16])
		if uz == 0 || uz > maksMetinBayt || ofset+metinBaslikBayt+int64(uz) > boy {
			break
		}
		metin := make([]byte, uz)
		if n, err := mf.ReadAt(metin, ofset+metinBaslikBayt); err != nil || n != int(uz) {
			break
		}
		if crc32.ChecksumIEEE(metin) != crc {
			break
		}
		son := ofset + metinBaslikBayt + int64(uz)
		kayitlar = append(kayitlar, metinKayit{id: id, ofset: ofset, son: son})
		ofset = son
	}

	if err := kesVeSync(mf, ofset); err != nil {
		return nil, 0, err
	}
	return kayitlar, ofset, nil
}

func kurtarVektor(vf *os.File) ([]uint64, int64, error) {
	st, err := vf.Stat()
	if err != nil {
		return nil, 0, err
	}
	boy := st.Size()
	adet := int(boy / vektorKayitBayt)
	gecerliBoy := int64(adet) * vektorKayitBayt
	if err := kesVeSync(vf, gecerliBoy); err != nil {
		return nil, 0, err
	}

	idler := make([]uint64, adet)
	idBuf := make([]byte, 8)
	for i := 0; i < adet; i++ {
		if n, err := vf.ReadAt(idBuf, int64(i)*vektorKayitBayt); err != nil || n != 8 {
			gecerliBoy = int64(i) * vektorKayitBayt
			if terr := kesVeSync(vf, gecerliBoy); terr != nil {
				return nil, 0, terr
			}
			idler = idler[:i]
			break
		}
		idler[i] = binary.LittleEndian.Uint64(idBuf)
	}
	return idler, gecerliBoy, nil
}

func (d *DiskDepo) Kaydet(id uint64, metin string, v []byte) error {
	if len(v) != vektor.Bayt {
		return vektor.ErrBoyut
	}
	if len(metin) == 0 || len(metin) > maksMetinBayt {
		return errors.New("geçersiz metin uzunluğu")
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	if _, var_ := d.ofsetler[id]; var_ {
		return nil // idempotent: aynı id ikinci kez diske yazılmaz
	}

	metinBuf := make([]byte, metinBaslikBayt+len(metin))
	binary.LittleEndian.PutUint64(metinBuf[0:8], id)
	binary.LittleEndian.PutUint32(metinBuf[8:12], uint32(len(metin)))
	binary.LittleEndian.PutUint32(metinBuf[12:16], crc32.ChecksumIEEE([]byte(metin)))
	copy(metinBuf[16:], metin)

	metinOfset := d.metinBoyut
	n, err := d.metinDosya.Write(metinBuf)
	if err != nil {
		if n > 0 {
			_ = d.metinDosya.Truncate(metinOfset)
		}
		return err
	}
	if err := d.metinDosya.Sync(); err != nil {
		return err
	}
	d.metinBoyut += int64(n)

	vektorBuf := make([]byte, vektorKayitBayt)
	binary.LittleEndian.PutUint64(vektorBuf[0:8], id)
	copy(vektorBuf[8:], v)

	if vn, err := d.vektorDosya.Write(vektorBuf); err != nil {
		if vn > 0 {
			if st, serr := d.vektorDosya.Stat(); serr == nil {
				_ = d.vektorDosya.Truncate(st.Size() - int64(vn))
			}
		}
		return err
	}
	if err := d.vektorDosya.Sync(); err != nil {
		return err
	}

	d.ofsetler[id] = metinOfset
	return nil
}

func (d *DiskDepo) Getir(id uint64) (string, bool, error) {
	d.mu.RLock()
	defer d.mu.RUnlock()

	ofset, ok := d.ofsetler[id]
	if !ok {
		return "", false, nil
	}

	baslik := make([]byte, metinBaslikBayt)
	if n, err := d.metinDosya.ReadAt(baslik, ofset); err != nil || n != metinBaslikBayt {
		return "", false, err
	}
	uz := binary.LittleEndian.Uint32(baslik[8:12])
	metin := make([]byte, uz)
	if n, err := d.metinDosya.ReadAt(metin, ofset+metinBaslikBayt); err != nil || n != int(uz) {
		return "", false, err
	}
	return string(metin), true, nil
}

func (d *DiskDepo) Ara(sorgu []float32, k int) ([]vektor.Sonuc, error) {
	// TODO (Üye 2): mmap edilmiş vektor.dat üzerinde brute-force arama
	return nil, ErrYapilmadi
}

func (d *DiskDepo) Sayi() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.ofsetler)
}

func (d *DiskDepo) Kapat() error {
	d.mu.Lock()
	defer d.mu.Unlock()

	var ilkHata error
	if d.metinDosya != nil {
		if err := d.metinDosya.Close(); err != nil && ilkHata == nil {
			ilkHata = err
		}
		d.metinDosya = nil
	}
	if d.vektorDosya != nil {
		if err := d.vektorDosya.Close(); err != nil && ilkHata == nil {
			ilkHata = err
		}
		d.vektorDosya = nil
	}
	return ilkHata
}
