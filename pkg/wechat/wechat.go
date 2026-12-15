package wechat

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/git-jiadong/go-lame"
	"github.com/git-jiadong/go-silk"
	_ "github.com/mattn/go-sqlite3"
)

type WeChatInfo struct {
	ProcessID      uint32
	FilePath       string
	AcountName     string
	Version        string
	Is64Bits       bool
	DllBaseAddr    uintptr
	DllBaseSize    uint32
	DBKey          string
	StorageVersion int `json:"-"`
}

type WeChatInfoList struct {
	Info  []WeChatInfo `json:"Info"`
	Total int          `json:"Total"`
	Error string       `json:"Error,omitempty"`
}

type wechatMediaMSG struct {
	Key      string
	MsgSvrID int
	Buf      []byte
}

type wechatHeadImgMSG struct {
	userName string
	Buf      []byte
}

func ExportWeChatAllData(info WeChatInfo, expPath string, progress chan<- string) {
	defer close(progress)
	fileInfo, err := os.Stat(info.FilePath)
	if err != nil || !fileInfo.IsDir() {
		progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"%s error\"}", info.FilePath)
		return
	}
	if info.StorageVersion == 4 {
		exportWeChatV4AllData(info, expPath, progress)
		return
	}
	if !exportWeChatDateBase(info, expPath, progress) {
		return
	}

	exportWeChatBat(info, expPath, progress)
	exportWeChatVideoAndFile(info, expPath, progress)
	exportWeChatVoice(info, expPath, progress)
	exportWeChatHeadImage(info, expPath, progress)
}

func exportWeChatHeadImage(info WeChatInfo, expPath string, progress chan<- string) {
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat Head Image\", \"progress\": 81}"

	headImgPath := filepath.Join(expPath, "FileStorage", "HeadImage")
	if _, err := os.Stat(headImgPath); err != nil {
		if err := os.MkdirAll(headImgPath, 0755); err != nil {
			log.Printf("MkdirAll %s failed: %v\n", headImgPath, err)
			progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"%v error\"}", err)
			return
		}
	}

	handleNumber := int64(0)
	fileNumber := int64(0)

	var wg sync.WaitGroup
	var reportWg sync.WaitGroup
	quitChan := make(chan struct{})
	MSGChan := make(chan wechatHeadImgMSG, 100)
	go func() {
		for {
			miscDBPath := filepath.Join(expPath, "Msg", "Misc.db")
			_, err := os.Stat(miscDBPath)
			if err != nil {
				log.Println("no exist:", miscDBPath)
				break
			}

			db, err := sql.Open("sqlite3", miscDBPath)
			if err != nil {
				log.Printf("open %s failed: %v\n", miscDBPath, err)
				break
			}
			defer db.Close()

			err = db.QueryRow("select count(*) from ContactHeadImg1;").Scan(&fileNumber)
			if err != nil {
				log.Println("select count(*) failed", err)
				break
			}
			log.Println("ContactHeadImg1 fileNumber", fileNumber)
			rows, err := db.Query("select ifnull(usrName,'') as usrName, ifnull(smallHeadBuf,'') as smallHeadBuf from ContactHeadImg1;")
			if err != nil {
				log.Printf("Query failed: %v\n", err)
				break
			}

			msg := wechatHeadImgMSG{}
			for rows.Next() {
				err := rows.Scan(&msg.userName, &msg.Buf)
				if err != nil {
					log.Println("Scan failed: ", err)
					break
				}

				MSGChan <- msg
			}
			break
		}
		close(MSGChan)
	}()

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for msg := range MSGChan {
				imgPath := filepath.Join(headImgPath, msg.userName+".headimg")
				for {
					// log.Println("imgPath:", imgPath, len(msg.Buf))
					_, err := os.Stat(imgPath)
					if err == nil {
						break
					}
					if len(msg.userName) == 0 || len(msg.Buf) == 0 {
						break
					}
					err = os.WriteFile(imgPath, msg.Buf[:], 0666)
					if err != nil {
						log.Println("WriteFile:", imgPath, err)
					}
					break
				}
				atomic.AddInt64(&handleNumber, 1)
			}
		}()
	}

	reportWg.Add(1)
	go func() {
		defer reportWg.Done()
		for {
			select {
			case <-quitChan:
				log.Println("WeChat Head Image report progress end")
				return
			default:
				if fileNumber != 0 {
					filePercent := progressRatio(handleNumber, fileNumber)
					totalPercent := 81 + (filePercent * (100 - 81))
					totalPercentStr := fmt.Sprintf("{\"status\":\"processing\", \"result\":\"export WeChat Head Image doing\", \"progress\": %d}", int(totalPercent))
					progress <- totalPercentStr
				}
				time.Sleep(time.Second)
			}
		}
	}()

	wg.Wait()
	close(quitChan)
	reportWg.Wait()
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat Head Image end\", \"progress\": 100}"
}

func exportWeChatVoice(info WeChatInfo, expPath string, progress chan<- string) {
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat voice start\", \"progress\": 61}"

	voicePath := filepath.Join(expPath, "FileStorage", "Voice")
	if _, err := os.Stat(voicePath); err != nil {
		if err := os.MkdirAll(voicePath, 0755); err != nil {
			log.Printf("MkdirAll %s failed: %v\n", voicePath, err)
			progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"%v error\"}", err)
			return
		}
	}

	handleNumber := int64(0)
	fileNumber := int64(0)
	index := 0
	for {
		mediaMSGDB := filepath.Join(expPath, "Msg", "Multi", fmt.Sprintf("MediaMSG%d.db", index))
		_, err := os.Stat(mediaMSGDB)
		if err != nil {
			break
		}
		index += 1
		fileNumber += 1
	}

	var wg sync.WaitGroup
	var reportWg sync.WaitGroup
	quitChan := make(chan struct{})
	index = -1
	MSGChan := make(chan wechatMediaMSG, 100)
	go func() {
		for {
			index += 1
			mediaMSGDB := filepath.Join(expPath, "Msg", "Multi", fmt.Sprintf("MediaMSG%d.db", index))
			_, err := os.Stat(mediaMSGDB)
			if err != nil {
				break
			}

			db, err := sql.Open("sqlite3", mediaMSGDB)
			if err != nil {
				log.Printf("open %s failed: %v\n", mediaMSGDB, err)
				continue
			}
			defer db.Close()

			rows, err := db.Query("select Key, Reserved0, Buf from Media;")
			if err != nil {
				log.Printf("Query failed: %v\n", err)
				continue
			}

			msg := wechatMediaMSG{}
			for rows.Next() {
				err := rows.Scan(&msg.Key, &msg.MsgSvrID, &msg.Buf)
				if err != nil {
					log.Println("Scan failed: ", err)
					break
				}

				MSGChan <- msg
			}
			atomic.AddInt64(&handleNumber, 1)
		}
		close(MSGChan)
	}()

	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for msg := range MSGChan {
				mp3Path := filepath.Join(voicePath, fmt.Sprintf("%d.mp3", msg.MsgSvrID))
				_, err := os.Stat(mp3Path)
				if err == nil {
					continue
				}

				err = silkToMp3(msg.Buf[:], mp3Path)
				if err != nil {
					log.Printf("silkToMp3 %s failed: %v\n", mp3Path, err)
				}
			}
		}()
	}

	reportWg.Add(1)
	go func() {
		defer reportWg.Done()
		for {
			select {
			case <-quitChan:
				log.Println("WeChat voice report progress end")
				return
			default:
				filePercent := progressRatio(handleNumber, fileNumber)
				totalPercent := 61 + (filePercent * (80 - 61))
				totalPercentStr := fmt.Sprintf("{\"status\":\"processing\", \"result\":\"export WeChat voice doing\", \"progress\": %d}", int(totalPercent))
				progress <- totalPercentStr
				time.Sleep(time.Second)
			}
		}
	}()

	wg.Wait()
	close(quitChan)
	reportWg.Wait()
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat voice end\", \"progress\": 80}"
}

func exportWeChatVideoAndFile(info WeChatInfo, expPath string, progress chan<- string) {
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat Video and File start\", \"progress\": 41}"
	videoRootPath := filepath.Join(info.FilePath, "FileStorage", "Video")
	fileRootPath := filepath.Join(info.FilePath, "FileStorage", "File")
	cacheRootPath := filepath.Join(info.FilePath, "FileStorage", "Cache")

	rootPaths := []string{videoRootPath, fileRootPath, cacheRootPath}

	handleNumber := int64(0)
	fileNumber := int64(0)
	for _, path := range rootPaths {
		fileNumber += getPathFileNumber(path, "")
	}
	log.Println("VideoAndFile ", fileNumber)

	var wg sync.WaitGroup
	var reportWg sync.WaitGroup
	quitChan := make(chan struct{})
	taskChan := make(chan [2]string, 100)
	go func() {
		for _, rootPath := range rootPaths {
			log.Println(rootPath)
			if _, err := os.Stat(rootPath); err != nil {
				continue
			}
			err := filepath.Walk(rootPath, func(path string, finfo os.FileInfo, err error) error {
				if err != nil {
					log.Printf("filepath.Walk：%v\n", err)
					return err
				}

				if !finfo.IsDir() {
					expFile := exportFilePath(expPath, info.FilePath, path)
					_, err := os.Stat(filepath.Dir(expFile))
					if err != nil {
						os.MkdirAll(filepath.Dir(expFile), 0755)
					}

					task := [2]string{path, expFile}
					taskChan <- task
					return nil
				}

				return nil
			})
			if err != nil {
				log.Println("filepath.Walk:", err)
				progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"%v\"}", err)
			}
		}
		close(taskChan)
	}()

	for i := 1; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range taskChan {
				_, err := os.Stat(task[1])
				if err == nil {
					atomic.AddInt64(&handleNumber, 1)
					continue
				}
				_, err = copyFile(task[0], task[1])
				if err != nil {
					log.Println("DecryptDat:", err)
					progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"copyFile %v\"}", err)
				}
				atomic.AddInt64(&handleNumber, 1)
			}
		}()
	}
	reportWg.Add(1)
	go func() {
		defer reportWg.Done()
		for {
			select {
			case <-quitChan:
				log.Println("WeChat Video and File report progress end")
				return
			default:
				filePercent := progressRatio(handleNumber, fileNumber)
				totalPercent := 41 + (filePercent * (60 - 41))
				totalPercentStr := fmt.Sprintf("{\"status\":\"processing\", \"result\":\"export WeChat Video and File doing\", \"progress\": %d}", int(totalPercent))
				progress <- totalPercentStr
				time.Sleep(time.Second)
			}
		}
	}()
	wg.Wait()
	close(quitChan)
	reportWg.Wait()
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat Video and File end\", \"progress\": 60}"
}

func exportWeChatBat(info WeChatInfo, expPath string, progress chan<- string) {
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat Dat start\", \"progress\": 21}"
	datRootPath := filepath.Join(info.FilePath, "FileStorage", "MsgAttach")
	imageRootPath := filepath.Join(info.FilePath, "FileStorage", "Image")
	rootPaths := []string{datRootPath, imageRootPath}

	handleNumber := int64(0)
	fileNumber := int64(0)
	for i := range rootPaths {
		fileNumber += getPathFileNumber(rootPaths[i], ".dat")
	}
	log.Println("DatFileNumber ", fileNumber)

	var wg sync.WaitGroup
	var reportWg sync.WaitGroup
	quitChan := make(chan struct{})
	taskChan := make(chan [2]string, 100)
	go func() {
		for i := range rootPaths {
			if _, err := os.Stat(rootPaths[i]); err != nil {
				continue
			}

			err := filepath.Walk(rootPaths[i], func(path string, finfo os.FileInfo, err error) error {
				if err != nil {
					log.Printf("filepath.Walk：%v\n", err)
					return err
				}

				if !finfo.IsDir() && strings.HasSuffix(path, ".dat") {
					expFile := exportFilePath(expPath, info.FilePath, path)
					_, err := os.Stat(filepath.Dir(expFile))
					if err != nil {
						os.MkdirAll(filepath.Dir(expFile), 0755)
					}

					task := [2]string{path, expFile}
					taskChan <- task
					return nil
				}

				return nil
			})

			if err != nil {
				log.Println("filepath.Walk:", err)
				progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"%v\"}", err)
			}
		}
		close(taskChan)
	}()

	for i := 1; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range taskChan {
				_, err := os.Stat(task[1])
				if err == nil {
					atomic.AddInt64(&handleNumber, 1)
					continue
				}
				err = DecryptDat(task[0], task[1])
				if err != nil {
					log.Println("DecryptDat:", err)
					progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"DecryptDat %v\"}", err)
				}
				atomic.AddInt64(&handleNumber, 1)
			}
		}()
	}
	reportWg.Add(1)
	go func() {
		defer reportWg.Done()
		for {
			select {
			case <-quitChan:
				log.Println("WeChat Dat report progress end")
				return
			default:
				filePercent := progressRatio(handleNumber, fileNumber)
				totalPercent := 21 + (filePercent * (40 - 21))
				totalPercentStr := fmt.Sprintf("{\"status\":\"processing\", \"result\":\"export WeChat Dat doing\", \"progress\": %d}", int(totalPercent))
				progress <- totalPercentStr
				time.Sleep(time.Second)
			}
		}
	}()
	wg.Wait()
	close(quitChan)
	reportWg.Wait()
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat Dat end\", \"progress\": 40}"
}

func exportWeChatDateBase(info WeChatInfo, expPath string, progress chan<- string) bool {

	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat DateBase start\", \"progress\": 1}"

	dbKey, err := hex.DecodeString(info.DBKey)
	if err != nil {
		log.Println("DecodeString:", err)
		progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"%v\"}", err)
		return false
	}

	handleNumber := int64(0)
	fileNumber := getPathFileNumber(filepath.Join(info.FilePath, "Msg"), ".db")
	var wg sync.WaitGroup
	var reportWg sync.WaitGroup
	quitChan := make(chan struct{})
	taskChan := make(chan [2]string, 20)
	go func() {
		err = filepath.Walk(filepath.Join(info.FilePath, "Msg"), func(path string, finfo os.FileInfo, err error) error {
			if err != nil {
				log.Printf("filepath.Walk：%v\n", err)
				return err
			}
			if !finfo.IsDir() && strings.HasSuffix(path, ".db") {
				expFile := exportFilePath(expPath, info.FilePath, path)
				_, err := os.Stat(filepath.Dir(expFile))
				if err != nil {
					os.MkdirAll(filepath.Dir(expFile), 0755)
				}

				task := [2]string{path, expFile}
				taskChan <- task
			}

			return nil
		})
		if err != nil {
			log.Println("filepath.Walk:", err)
			progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"%v\"}", err)
		}
		close(taskChan)
	}()

	for i := 1; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range taskChan {
				if filepath.Base(task[0]) == "xInfo.db" {
					copyFile(task[0], task[1])
				} else {
					err = DecryptDataBase(task[0], dbKey, task[1])
					if err != nil {
						log.Println("DecryptDataBase:", err)
						progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":\"%s %v\"}", task[0], err)
					}
				}
				atomic.AddInt64(&handleNumber, 1)
			}
		}()
	}

	reportWg.Add(1)
	go func() {
		defer reportWg.Done()
		for {
			select {
			case <-quitChan:
				log.Println("WeChat DateBase report progress end")
				return
			default:
				filePercent := progressRatio(handleNumber, fileNumber)
				totalPercent := 1 + (filePercent * (20 - 1))
				totalPercentStr := fmt.Sprintf("{\"status\":\"processing\", \"result\":\"export WeChat DateBase doing\", \"progress\": %d}", int(totalPercent))
				progress <- totalPercentStr
				time.Sleep(time.Second)
			}
		}
	}()
	wg.Wait()
	close(quitChan)
	reportWg.Wait()
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat DateBase end\", \"progress\": 20}"
	return true
}

func (info WeChatInfo) String() string {
	return fmt.Sprintf("PID: %d\nVersion: v%s\nBaseAddr: 0x%08X\nDllSize: %d\nIs 64Bits: %v\nFilePath %s\nAcountName: %s",
		info.ProcessID, info.Version, info.DllBaseAddr, info.DllBaseSize, info.Is64Bits, info.FilePath, info.AcountName)
}

func copyFile(src, dst string) (int64, error) {
	sourceFile, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer sourceFile.Close()

	destFile, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	defer destFile.Close()

	bytesWritten, err := io.Copy(destFile, sourceFile)
	if err != nil {
		return bytesWritten, err
	}

	return bytesWritten, nil
}

func silkToMp3(amrBuf []byte, mp3Path string) error {
	amrReader := bytes.NewReader(amrBuf)

	var pcmBuffer bytes.Buffer
	sr := silk.NewWriter(&pcmBuffer)
	sr.Decoder.SetSampleRate(24000)
	amrReader.WriteTo(sr)
	sr.Close()

	if pcmBuffer.Len() == 0 {
		return errors.New("silk to mp3 failed " + mp3Path)
	}

	of, err := os.Create(mp3Path)
	if err != nil {
		return nil
	}
	defer of.Close()

	wr := lame.NewWriter(of)
	wr.Encoder.SetInSamplerate(24000)
	wr.Encoder.SetOutSamplerate(24000)
	wr.Encoder.SetNumChannels(1)
	wr.Encoder.SetQuality(5)
	// IMPORTANT!
	wr.Encoder.InitParams()

	pcmBuffer.WriteTo(wr)
	wr.Close()

	return nil
}

func getPathFileNumber(targetPath string, fileSuffix string) int64 {

	number := int64(0)
	err := filepath.Walk(targetPath, func(path string, finfo os.FileInfo, err error) error {
		if err != nil {
			log.Printf("filepath.Walk：%v\n", err)
			return err
		}
		if !finfo.IsDir() && strings.HasSuffix(path, fileSuffix) {
			number += 1
		}

		return nil
	})
	if err != nil {
		log.Println("filepath.Walk:", err)
	}

	return number
}

func ExportWeChatHeadImage(exportPath string) {
	progress := make(chan string)
	info := WeChatInfo{}

	miscDBPath := filepath.Join(exportPath, "Msg", "Misc.db")
	_, err := os.Stat(miscDBPath)
	if err != nil {
		log.Println("no exist:", miscDBPath)
		return
	}

	headImgPath := filepath.Join(exportPath, "FileStorage", "HeadImage")
	if _, err := os.Stat(headImgPath); err == nil {
		log.Println("has HeadImage")
		return
	}

	go func() {
		exportWeChatHeadImage(info, exportPath, progress)
		close(progress)
	}()

	for p := range progress {
		log.Println(p)
	}
	log.Println("ExportWeChatHeadImage done")
}

func progressRatio(done, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(done) / float64(total)
}

func exportFilePath(exportRoot, sourceRoot, sourcePath string) string {
	rel, err := filepath.Rel(sourceRoot, sourcePath)
	if err != nil {
		return filepath.Join(exportRoot, filepath.Base(sourcePath))
	}
	return filepath.Join(exportRoot, rel)
}
