/*
This utility sets wallpaper from directory specified as cli argument. Wallpaper can be random or
closest to the specified color accorinding to cli arguments.
*/
package main

import (
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	_ "image/jpeg"
	_ "image/png"

	"github.com/andbar-ru/average_color"

	"wallpaper/logger"
	"wallpaper/utils"
)

// Флаги и аргумент командной строки
var (
	help      bool
	dir       string
	random    bool
	maxImages int

	targetColor *color.NRGBA
)

var (
	colorRgx        = regexp.MustCompile(`^#?[0-9a-fA-F]{6}$`)
	log             = logger.NewConsoleLogger(0)
	validExtensions = map[string]struct{}{
		".png":  {},
		".jpg":  {},
		".jpeg": {},
	}
	numWorkers = map[string]int{
		"genImages":    0,
		"genAvgColors": 0,
		"genDistances": 1,
	}
)

type Image struct {
	Path     string
	Image    image.Image
	AvgColor color.NRGBA
	Distance float64
}

func check(err error) {
	if err != nil {
		log.Panic(err)
	}
}

func printHelpAndExit(err error) {
	exitCode := 0
	if err != nil {
		fmt.Printf("Error: %v\n\n", err)
		exitCode = 1
	}

	fmt.Printf("Usage: %s [flags] <color>\n\n", os.Args[0])
	fmt.Print("Color is given in format 'rrggbb' or '#rrggbb'.\n\n")
	fmt.Println("Available flags:")
	flag.PrintDefaults()

	os.Exit(exitCode)
}

func initFlags() {
	flag.BoolVar(&help, "help", false, "print this help")
	flag.StringVar(&dir, "dir", "", "directory to take wallpaper from (required)")
	flag.BoolVar(&random, "random", false, "set random wallpaper")
	flag.IntVar(&maxImages, "max-images", 0, "set maximum number of images to process to avoid continuous running")

	flag.Parse()

	if help {
		printHelpAndExit(nil)
	}
	if dir == "" {
		printHelpAndExit(errors.New("-dir is required"))
	}

	if len(flag.Args()) > 0 {
		colorStr := flag.Arg(0)
		if !colorRgx.MatchString(colorStr) {
			printHelpAndExit(errors.New("color argument has wrong format."))
		}
		colorStr = strings.TrimPrefix(colorStr, "#")
		red, err := strconv.ParseUint(colorStr[0:2], 16, 8)
		check(err)
		green, err := strconv.ParseUint(colorStr[2:4], 16, 8)
		check(err)
		blue, err := strconv.ParseUint(colorStr[4:6], 16, 8)
		check(err)
		targetColor = &color.NRGBA{uint8(red), uint8(green), uint8(blue), 0xff}
	}

	if maxImages < 0 {
		printHelpAndExit(errors.New("-max-images must be >= 0"))
	}

	if targetColor == nil && !random {
		log.Warn("neither target color nor -random is specified. Set -random")
		random = true
	}
	if random && targetColor != nil {
		log.Warn("-random and color are both specified. -random has higher priority.")
	}
}

func init() {
	initFlags()
}

func genImages(paths []string) <-chan Image {
	pathCh := make(chan string)
	go func() {
		for _, path := range paths {
			pathCh <- path
		}
		close(pathCh)
	}()

	ch := make(chan Image)
	var wg sync.WaitGroup
	for i := 0; i < numWorkers["genImages"]; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range pathCh {
				file, err := os.Open(path)
				check(err)
				img, _, err := image.Decode(file)
				if err != nil {
					log.Panic(fmt.Errorf("failed to decode image %s: %w", path, err))
				}
				file.Close()
				ch <- Image{Path: path, Image: img}
			}
		}()
	}

	go func() {
		wg.Wait()
		close(ch)
	}()

	return ch
}

func genAvgColors(images <-chan Image) <-chan Image {
	ch := make(chan Image)
	var wg sync.WaitGroup
	for i := 0; i < numWorkers["genAvgColors"]; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for img := range images {
				img.AvgColor = average_color.AverageColor(img.Image)
				ch <- img
			}
		}()
	}
	go func() {
		wg.Wait()
		close(ch)
	}()
	return ch
}

func genDistances(images <-chan Image) <-chan Image {
	ch := make(chan Image)
	var wg sync.WaitGroup
	for i := 0; i < numWorkers["genDistances"]; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for img := range images {
				img.Distance = utils.GetColorDistance(&img.AvgColor, targetColor)
				ch <- img
			}
		}()
	}
	go func() {
		wg.Wait()
		close(ch)
	}()
	return ch
}

func main() {
	files := make([]string, 0)
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		check(err)
		ext := strings.ToLower(filepath.Ext(path))
		if _, ok := validExtensions[ext]; ok {
			files = append(files, path)
		}
		return nil
	})
	if len(files) == 0 {
		log.Error(fmt.Sprintf("There are no image files in directory %q.", dir))
		os.Exit(0)
	}

	if random {
		path := files[rand.Intn(len(files))]
		log.Info(path)
		err := utils.SetWallpaper(path)
		check(err)
		return
	}

	if targetColor == nil {
		log.Panic("targetColor is nil. Don't know what to do")
	}

	log.Info(fmt.Sprintf("Searching image closest to the color %q.", utils.Color2hex(targetColor)))

	numcpu := runtime.NumCPU()
	numWorkers["genAvgColors"] = numcpu / 4
	if numWorkers["genAvgColors"] <= 0 {
		numWorkers["genAvgColors"] = 1
	}
	numWorkers["genImages"] = numcpu - numWorkers["genAvgColors"] - numWorkers["genDistances"]
	if numWorkers["genImages"] <= 0 {
		numWorkers["genImages"] = 1
	}

	if maxImages > 0 && maxImages < len(files) {
		rand.Shuffle(len(files), func(i, j int) {
			files[i], files[j] = files[j], files[i]
		})
		files = files[:maxImages]
	}

	resultPath := ""
	resultDistance := 500.0

	log.Debug(fmt.Sprintf("Processing %d files", len(files)))

	images := genImages(files)
	imagesWithAvgColor := genAvgColors(images)
	imagesWithDistance := genDistances(imagesWithAvgColor)

	i := 0
	for img := range imagesWithDistance {
		i++
		if i%10 == 0 {
			fmt.Print(i)
		} else {
			fmt.Print(".")
		}
		if img.Distance < resultDistance {
			resultDistance = img.Distance
			resultPath = img.Path
		}
	}

	fmt.Println()
	log.Info(fmt.Sprintf("file: %q, distance: %.2f", resultPath, resultDistance))
	err := utils.SetWallpaper(resultPath)
	check(err)
}
