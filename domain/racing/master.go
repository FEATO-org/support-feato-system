package racing

import (
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"sync"
	"unicode/utf8"
)

const (
	LegacyMasterVersion  = "1"
	V9MasterVersion      = "2"
	MasterVersion        = LegacyMasterVersion
	DefaultMasterVersion = V9MasterVersion
)

type Master struct {
	Version  string
	Seed     int64
	Horses   []Horse
	Trainers []Trainer
	Courses  []Course
}

type Horse struct {
	ID              int
	Name            string
	Division        int
	Sex             string
	TrainerID       int
	Abilities       [5]int // speed, stamina, power, guts, wisdom
	Distance        [4]int // sprint, mile, middle, long
	DistancePrimary int
	Style           [4]int // front-runner, prominent, midfield, closer
	StylePrimary    int
	Left, Right     int
	Turf, Dirt      int
	Wet             int
}

type Trainer struct {
	ID     int
	Name   string
	Type   string // standard or individual
	Traits []string
}

type Course struct {
	ID        int
	Name      string
	Direction string
	Straight  int
	Corner    string
	Slope     string
	Distances []int
}

var aptitudeOnce sync.Once
var distanceOptions, styleOptions [4][][4]int

func prepareAptitudes() {
	for a := -5; a <= 5; a++ {
		for b := -5; b <= 5; b++ {
			for c := -5; c <= 5; c++ {
				d := 5 - a - b - c
				v := [4]int{a, b, c, d}
				for primary := range v {
					if validDistance(v, primary) {
						distanceOptions[primary] = append(distanceOptions[primary], v)
					}
				}
			}
		}
	}
	for a := -3; a <= 10; a++ {
		for b := -3; b <= 10; b++ {
			for c := -3; c <= 10; c++ {
				d := 5 - a - b - c
				v := [4]int{a, b, c, d}
				for primary := range v {
					if validStyle(v, primary) {
						styleOptions[primary] = append(styleOptions[primary], v)
					}
				}
			}
		}
	}
}

func validDistance(v [4]int, primary int) bool {
	if primary < 0 || primary >= 4 {
		return false
	}
	caps := [4]int{5, 4, 2, 1}
	sum := 0
	for i, n := range v {
		gap := i - primary
		if gap < 0 {
			gap = -gap
		}
		if n < -5 || n > 5 || n > v[primary] || n > caps[gap] {
			return false
		}
		sum += n
	}
	return sum == 5
}

func validStyle(v [4]int, primary int) bool {
	if primary < 0 || primary >= 4 {
		return false
	}
	sum := 0
	for _, n := range v {
		if n < -3 || n > 10 || n > v[primary] {
			return false
		}
		sum += n
	}
	return sum == 5
}

func shuffled[T any](r *rand.Rand, values []T) []T {
	out := append([]T(nil), values...)
	r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func repeatedCounts(counts []int) []int {
	var result []int
	for value, count := range counts {
		for i := 0; i < count; i++ {
			result = append(result, value)
		}
	}
	return result
}

type abilityTriangle struct{ low, mode, high float64 }

var legacyD1Abilities = abilityTriangle{300, 330, 450}
var legacyD2Abilities = abilityTriangle{180, 260, 299}
var v9D1Abilities = abilityTriangle{300, 315, 390}
var v9D2Abilities = abilityTriangle{180, 280, 320}

const (
	v9D1MixPurpose        = 221
	v9AbilityTotalPurpose = 222
)

func (d abilityTriangle) total(u float64) int {
	if u < (d.mode-d.low)/(d.high-d.low) {
		return int(math.Round(d.low + math.Sqrt(u*(d.high-d.low)*(d.mode-d.low))))
	}
	return int(math.Round(d.high - math.Sqrt((1-u)*(d.high-d.low)*(d.high-d.mode))))
}

// V9ReferenceD1Draw identifies the original-distribution component of the D1 mixture.
func V9ReferenceD1Draw(seed int64, horseID int) bool {
	return draw(seed, horseID, v9D1MixPurpose) >= .9
}

func randomAbilities(r *rand.Rand, seed int64, id, division, primary int, version string) [5]int {
	distribution := legacyD2Abilities
	if division == 1 {
		distribution = legacyD1Abilities
	}
	// Keep the original stream position for ability types, weights, and all other attributes.
	u := r.Float64()
	if version == V9MasterVersion {
		u = draw(seed, id, v9AbilityTotalPurpose)
		if division == 2 {
			distribution = v9D2Abilities
		} else if !V9ReferenceD1Draw(seed, id) {
			distribution = v9D1Abilities
		}
	}
	total := distribution.total(u)
	weights := [][5]float64{{20, 20, 20, 20, 20}, {30, 15, 25, 15, 15}, {15, 35, 15, 20, 15}, {20, 15, 35, 15, 15}, {15, 20, 15, 35, 15}, {20, 15, 15, 15, 35}, {35, 30, 20, 10, 5}}
	typeDraw := r.Intn(100)
	typeIndex := 0
	for _, threshold := range []int{25, 40, 55, 70, 80, 90} {
		if typeDraw >= threshold {
			typeIndex++
		}
	}
	w := weights[typeIndex]
	if typeIndex == 6 {
		r.Shuffle(5, func(i, j int) { w[i], w[j] = w[j], w[i] })
	}
	for i := range w {
		w[i] *= 0.7 + r.Float64()*0.6
	}
	switch primary {
	case 0:
		w[0] *= 1.1
		w[2] *= 1.1
	case 1:
		w[0] *= 1.1
	case 3:
		w[1] *= 1.1
		w[3] *= 1.1
	}
	// Repeatedly assign weighted ideal quotas, capping each ability at 100.
	var result [5]int
	remaining := total
	for remaining > 0 {
		weightSum := 0.0
		for i := range w {
			if result[i] < 100 {
				weightSum += w[i]
			}
		}
		assigned := 0
		var fractions [5]float64
		for i := range w {
			if result[i] == 100 {
				continue
			}
			quota := float64(remaining) * w[i] / weightSum
			n := int(quota)
			if n > 100-result[i] {
				n = 100 - result[i]
			}
			result[i] += n
			assigned += n
			fractions[i] = quota - float64(int(quota))
		}
		remaining -= assigned
		if remaining == 0 {
			break
		}
		best := -1
		for i := range w {
			if result[i] < 100 && (best < 0 || fractions[i] > fractions[best]) {
				best = i
			}
		}
		result[best]++
		remaining--
	}
	return result
}

func traitsConflict(a, b Trait) bool {
	for _, id := range a.Conflicts {
		if id == b.ID {
			return true
		}
	}
	for _, id := range b.Conflicts {
		if id == a.ID {
			return true
		}
	}
	return false
}

// GenerateMaster creates a single reproducible structural candidate. The caller
// performs the separate 52-week scheduling screen before committing it.
func GenerateMaster(seed int64) (Master, error) {
	return GenerateMasterVersion(seed, LegacyMasterVersion)
}

func SupportsMasterVersion(version string) bool {
	return version == LegacyMasterVersion || version == V9MasterVersion
}

// GenerateMasterVersion reproduces the immutable master for the specified generation version.
func GenerateMasterVersion(seed int64, version string) (Master, error) {
	if !SupportsMasterVersion(version) {
		return Master{}, fmt.Errorf("unsupported master version %q", version)
	}
	aptitudeOnce.Do(prepareAptitudes)
	r := rand.New(rand.NewSource(seed))
	m := Master{Version: version, Seed: seed, Courses: Courses()}
	names := shuffled(r, horseNames())
	trainerNames := shuffled(r, trainerNames())
	types := shuffled(r, append(repeatedCounts([]int{7}), repeatedCounts([]int{0, 3})...))
	catalog := Traits()
	for i := 0; i < 10; i++ {
		trainer := Trainer{ID: i + 1, Name: trainerNames[i], Type: "standard"}
		positive := 2
		if types[i] == 1 {
			trainer.Type = "individual"
			positive = 3
		}
		var selected []Trait
		// Choose the negative first, then draw each eligible positive uniformly.
		if trainer.Type == "individual" {
			selected = append(selected, catalog[20+r.Intn(10)])
		}
		for len(selected) < positive+types[i] {
			var eligible []Trait
			for _, candidate := range catalog[:20] {
				valid := true
				for _, existing := range selected {
					if existing.ID == candidate.ID || traitsConflict(existing, candidate) {
						valid = false
						break
					}
				}
				if valid {
					eligible = append(eligible, candidate)
				}
			}
			selected = append(selected, eligible[r.Intn(len(eligible))])
		}
		for _, trait := range selected {
			trainer.Traits = append(trainer.Traits, trait.ID)
		}
		m.Trainers = append(m.Trainers, trainer)
	}
	d1Trainers := shuffled(r, []int{1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 8, 9, 10})
	// Randomize which stables receive two D1 horses.
	trainerOrder := shuffled(r, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	counts := [11]int{}
	for _, index := range d1Trainers {
		counts[trainerOrder[index-1]]++
	}
	var trainerByDivision [2][]int
	for i := 1; i <= 10; i++ {
		for j := 0; j < counts[i]; j++ {
			trainerByDivision[0] = append(trainerByDivision[0], i)
		}
		for j := counts[i]; j < 4; j++ {
			trainerByDivision[1] = append(trainerByDivision[1], i)
		}
	}
	for i := range trainerByDivision {
		trainerByDivision[i] = shuffled(r, trainerByDivision[i])
	}
	styleByDivision := [2][]int{shuffled(r, repeatedCounts([]int{3, 5, 5, 3})), shuffled(r, repeatedCounts([]int{5, 7, 7, 5}))}
	turf := shuffled(r, repeatedCounts([]int{0, 0, 8, 12, 14, 6}))
	sexByDivision := [2][]string{shuffled(r, []string{"male", "male", "male", "male", "male", "male", "male", "male", "female", "female", "female", "female", "female", "female", "female", "gelding"}), shuffled(r, []string{"male", "male", "male", "male", "male", "male", "male", "male", "male", "male", "male", "male", "female", "female", "female", "female", "female", "female", "female", "female", "female", "gelding", "gelding", "gelding"})}
	nameIndex := 0
	for division := 1; division <= 2; division++ {
		count := 16
		if division == 2 {
			count = 24
		}
		primary := shuffled(r, repeatedCounts([]int{count / 4, count / 4, count / 4, count / 4}))
		for i := 0; i < count; i++ {
			dp, sp := primary[i], styleByDivision[division-1][i]
			h := Horse{ID: nameIndex + 1, Name: names[nameIndex], Division: division, Sex: sexByDivision[division-1][i], TrainerID: trainerByDivision[division-1][i], DistancePrimary: dp, StylePrimary: sp}
			h.Abilities = randomAbilities(r, seed, h.ID, division, dp, version)
			h.Distance = distanceOptions[dp][r.Intn(len(distanceOptions[dp]))]
			h.Style = styleOptions[sp][r.Intn(len(styleOptions[sp]))]
			h.Left = r.Intn(6)
			h.Right = 5 - h.Left
			h.Turf = turf[nameIndex]
			h.Dirt = 5 - h.Turf
			wetDraw := r.Intn(100)
			for _, threshold := range []int{5, 15, 35, 65, 85, 95} {
				if wetDraw >= threshold {
					h.Wet++
				}
			}
			h.Wet -= 3
			m.Horses = append(m.Horses, h)
			nameIndex++
		}
	}
	if err := ValidateMaster(m); err != nil {
		return Master{}, err
	}
	return m, nil
}

func validHorseName(name string) bool {
	if n := utf8.RuneCountInString(name); n < 2 || n > 9 {
		return false
	}
	for _, c := range name {
		if (c < 'ァ' || c > 'ヺ') && c != 'ー' {
			return false
		}
	}
	return true
}

// ValidateMaster checks all structural invariants before persistence.
func ValidateMaster(m Master) error {
	switch m.Version {
	case LegacyMasterVersion:
		return validateMasterTotals(m, legacyD2Abilities)
	case V9MasterVersion:
		return validateMasterTotals(m, v9D2Abilities)
	default:
		return fmt.Errorf("unsupported master version %q", m.Version)
	}
}

func validateMasterTotals(m Master, d2 abilityTriangle) error {
	if len(m.Horses) != 40 || len(m.Trainers) != 10 || !reflect.DeepEqual(m.Courses, coursesV1()) {
		return fmt.Errorf("invalid master catalog or counts")
	}
	catalog := map[string]Trait{}
	for _, trait := range traitsV1() {
		catalog[trait.ID] = trait
	}
	trainers := map[int]Trainer{}
	trainerNames := map[string]bool{}
	trainerTypes := map[string]int{}
	for _, trainer := range m.Trainers {
		if trainer.ID < 1 || trainer.ID > 10 || trainers[trainer.ID].ID != 0 || trainer.Name == "" || trainerNames[trainer.Name] {
			return fmt.Errorf("invalid or duplicate trainer %d", trainer.ID)
		}
		trainers[trainer.ID] = trainer
		trainerNames[trainer.Name] = true
		trainerTypes[trainer.Type]++
		positive, negative := 0, 0
		selected := map[string]bool{}
		for _, id := range trainer.Traits {
			trait, ok := catalog[id]
			if !ok || selected[id] {
				return fmt.Errorf("invalid or duplicate trainer trait %q", id)
			}
			for previous := range selected {
				if traitsConflict(trait, catalog[previous]) {
					return fmt.Errorf("conflicting trainer traits %q and %q", id, previous)
				}
			}
			selected[id] = true
			if trait.Positive {
				positive++
			} else {
				negative++
			}
		}
		if trainer.Type == "standard" && (positive != 2 || negative != 0) || trainer.Type == "individual" && (positive != 3 || negative != 1) || trainer.Type != "standard" && trainer.Type != "individual" {
			return fmt.Errorf("invalid trainer type or traits for %d", trainer.ID)
		}
	}
	if trainerTypes["standard"] != 7 || trainerTypes["individual"] != 3 {
		return fmt.Errorf("invalid trainer type distribution")
	}
	horseIDs := map[int]bool{}
	horseNames := map[string]bool{}
	var divisionCounts [3]int
	var primaries [3][4]int
	var styles [3][4]int
	var grass [6]int
	var stable [11][3]int
	sex := [3]map[string]int{nil, {}, {}}
	for _, h := range m.Horses {
		if h.ID < 1 || h.ID > 40 || horseIDs[h.ID] || !validHorseName(h.Name) || horseNames[h.Name] {
			return fmt.Errorf("invalid or duplicate horse %d", h.ID)
		}
		horseIDs[h.ID] = true
		horseNames[h.Name] = true
		if h.Division < 1 || h.Division > 2 || trainers[h.TrainerID].ID == 0 || h.Sex != "male" && h.Sex != "female" && h.Sex != "gelding" {
			return fmt.Errorf("invalid division, trainer or sex for horse %d", h.ID)
		}
		total := 0
		for _, ability := range h.Abilities {
			if ability < 1 || ability > 100 {
				return fmt.Errorf("invalid ability for horse %d", h.ID)
			}
			total += ability
		}
		if h.Division == 1 && (total < 300 || total > 450) || h.Division == 2 && (total < int(d2.low) || total > int(d2.high)) {
			return fmt.Errorf("invalid total for horse %d", h.ID)
		}
		if !validDistance(h.Distance, h.DistancePrimary) || !validStyle(h.Style, h.StylePrimary) || h.Left < 0 || h.Left > 5 || h.Right < 0 || h.Right > 5 || h.Left+h.Right != 5 || h.Turf < 2 || h.Turf > 5 || h.Dirt < 0 || h.Dirt > 5 || h.Turf+h.Dirt != 5 || h.Wet < -3 || h.Wet > 3 {
			return fmt.Errorf("invalid aptitude for horse %d", h.ID)
		}
		divisionCounts[h.Division]++
		primaries[h.Division][h.DistancePrimary]++
		styles[h.Division][h.StylePrimary]++
		grass[h.Turf]++
		stable[h.TrainerID][h.Division]++
		sex[h.Division][h.Sex]++
	}
	if divisionCounts[1] != 16 || divisionCounts[2] != 24 || primaries[1] != [4]int{4, 4, 4, 4} || primaries[2] != [4]int{6, 6, 6, 6} || grass != [6]int{0, 0, 8, 12, 14, 6} || sex[1]["male"] != 8 || sex[1]["female"] != 7 || sex[1]["gelding"] != 1 || sex[2]["male"] != 12 || sex[2]["female"] != 9 || sex[2]["gelding"] != 3 {
		return fmt.Errorf("invalid horse distribution")
	}
	for i := 0; i < 4; i++ {
		if styles[1][i] == 0 || styles[2][i] == 0 {
			return fmt.Errorf("missing running style")
		}
	}
	twoD1 := 0
	for i := 1; i <= 10; i++ {
		if stable[i][1]+stable[i][2] != 4 || stable[i][1] < 1 || stable[i][1] > 2 {
			return fmt.Errorf("invalid stable %d", i)
		}
		if stable[i][1] == 2 {
			twoD1++
		}
	}
	if twoD1 != 6 {
		return fmt.Errorf("invalid stable distribution")
	}
	return nil
}
