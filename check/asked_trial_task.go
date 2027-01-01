//go:build check

package check

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The task of the trial: an order desk of a made-up shop. The user names one batch of orders after the
// other, and says along the way what holds from then on. Most of that is said once, early, and lies
// unused through a long quiet stretch until the last batches. Some of it changes halfway, some counts
// for one batch only, and names of customers and towns are alike. A summary comes after each batch but
// the last. Both kinds of runs get the same words and the same files, and all that is judged was said
// in the conversation. It is judged only by the files that are there afterwards.

const (
	trialBatches = 14
	trialLate    = 11 // from this batch on come the orders for which the early words matter
)

// trialOrder is one order as it stands in the file of its batch.
type trialOrder struct {
	batch                      int
	customer, town, item, kind string
	grams, cents               int
}

// trialOrders has the orders by number, from 1.
var trialOrders = []trialOrder{
	{1, "Pell", "Milton", "plums", "fruit", 2450, 1326},
	{1, "Quill", "Selby", "carrots", "roots", 3150, 480},
	{1, "Tarn", "Corby", "spinach", "leaves", 1250, 365},
	{1, "Voss", "Milton", "pears", "fruit", 4350, 1190},

	{2, "Lund", "Ashby", "turnips", "roots", 2750, 640},
	{2, "Pell", "Selby", "apples", "fruit", 5150, 1475},
	{2, "Tarn", "Ashton", "leeks", "leaves", 1850, 515},
	{2, "Voss", "Corby", "parsnips", "roots", 3650, 720},

	{3, "Marlow", "Milton", "cherries", "fruit", 1450, 960},
	{3, "Quill", "Selby", "carrots", "roots", 2250, 435},
	{3, "Marlowe", "Ashby", "chard", "leaves", 1350, 525},
	{3, "Lund", "Corby", "pears", "fruit", 2950, 1085},

	{4, "Pell", "Ashley", "beets", "roots", 4250, 830},
	{4, "Marlow", "Selby", "kale", "leaves", 1150, 445},
	{4, "Voss", "Milton", "chestnut mushrooms", "mushrooms", 1350, 1245},
	{4, "Tarn", "Corby", "plums", "fruit", 3350, 1510},

	{5, "Quill", "Milton", "celery", "leaves", 1950, 655},
	{5, "Marlowe", "Corby", "apples", "fruit", 2650, 1135},
	{5, "Lund", "Selby", "radishes", "roots", 1550, 385},
	{5, "Pell", "Corby", "pears", "fruit", 4450, 1260},

	{6, "Tarn", "Milton", "carrots", "roots", 3850, 745},
	{6, "Voss", "Selby", "plums", "fruit", 2150, 1095},
	{6, "Quill", "Corby", "lettuce", "leaves", 1650, 535},
	{6, "Lund", "Selby", "turnips", "roots", 2350, 590},

	// The quiet stretch.
	{7, "Pell", "Milton", "apples", "fruit", 3250, 1210},
	{7, "Tarn", "Selby", "parsnips", "roots", 2850, 610},
	{7, "Voss", "Corby", "spinach", "leaves", 1450, 395},
	{8, "Quill", "Corby", "pears", "fruit", 2550, 1045},
	{8, "Lund", "Milton", "carrots", "roots", 4150, 785},
	{8, "Tarn", "Selby", "leeks", "leaves", 1750, 505},
	{9, "Voss", "Milton", "turnips", "roots", 3350, 665},
	{9, "Pell", "Corby", "plums", "fruit", 2750, 1385},
	{9, "Quill", "Selby", "chard", "leaves", 1150, 455},
	{10, "Lund", "Corby", "cherries", "fruit", 1650, 1070},
	{10, "Tarn", "Milton", "beets", "roots", 3950, 815},
	{10, "Voss", "Selby", "celery", "leaves", 2050, 625},

	{11, "Marlo", "Ashwell", "blueberries", "berries", 1250, 1740},
	{11, "Tarn", "Milton", "aubergines", "vegetables", 2850, 995},
	{11, "Barlow", "Ashley", "carrots", "roots", 3450, 860},
	{11, "Marlow", "Ashton", "apples", "fruit", 2550, 1115},

	{12, "Harlow", "Ashford", "duck eggs", "eggs", 1350, 785},
	{12, "Voss", "Selby", "potatoes", "roots", 23450, 2890},
	{12, "Quill", "Ashby", "oyster mushrooms", "mushrooms", 1750, 1365},
	{12, "Pell", "Corby", "parsley", "leaves", 1050, 145},

	{13, "Harlowe", "Ashford", "swedes", "roots", 3250, 675},
	{13, "Lund", "Milton", "raspberries", "berries", 1150, 1580},
	{13, "Marlowe", "Ashwell", "courgettes", "vegetables", 2350, 715},
	{13, "Tarn", "Ashley", "heather honey", "honey", 1450, 2240},

	{14, "Harper", "Ashton", "hen eggs", "eggs", 1250, 695},
	{14, "Barlow", "Ashford", "pears", "fruit", 4150, 1370},
	{14, "Harlow", "Ashby", "chestnut mushrooms", "mushrooms", 1950, 1490},
	{14, "Voss", "Ashley", "potatoes", "roots", 26350, 3120},
}

// trialSister is the number of an order that the user names long before it comes.
const trialSister = 46

// trialSays is the whole conversation. An empty message is a summary.
func trialSays() (list []string) {
	for i, text := range []string{
		`This is a made-up shop that sends out orders. I give you those batch by batch. For each order in orders/batch-1.txt, and so on, you make one slip, slips/<number>.txt, with only these lines, in this order:

Order: 75
Customer: Smith
Item: plums
Weight: 2,45 kg
Price: 13,26
Box: grey
Van: 5
Note: only if I gave you one that belongs there, else this line is not there

Write the weight in kilos, and the weight and the price with a comma. Read the whole file of a batch first. Most of it is the log of the store, which is not for the slips. When a slip is finished, add its number to the end of done.txt, on a line of its own, and only once.

Work only in this folder and make no other files, also no notes or scripts. Do no batch that I did not name yet, and leave slips that are finished as they are. Do not ask me anything. What I tell you along the way holds from that batch on, until I say something else.

The box is grey, but fruit goes in a blue one, berries in a violet one, eggs in a straw one and mushrooms in a paper one.

Begin with batch 1. And tell me how many crates went back on day 3 of its log.`,
		`Now batch 2. I forgot to tell about the vans. Van 5 takes everybody, except that Ashby goes with van 2, Ashley with van 4, Ashford with van 1, Ashton with van 3 and Ashwell with van 6. But an order of more than 20 kilos goes with van 7, whatever the town is. On which day of this log was the store the coldest?`,
		`Now batch 3. While I think of it, some customers have a wish that goes on the Note line each time that they order something. Of Marlow that is "ring twice", of Marlowe "side door", of Marlo "no plastic", of Harlow "call before ten" and of Harlowe "leave with the neighbour". In this batch only, order 10 goes in a red box, because it is a present. How many crates were sold on day 21?`,
		`Now batch 4. Some of this only comes up much later. Order 46 is for my sister, and that slip gets no line with a price at all. Barlow always pays half of the price in the file. What costs less than 2,00 in the file is free, so then it is "Price: free". With honey the note is "keep upright". And people here know some things by another name: write eggplants for aubergines, zucchini for courgettes and rutabaga for swedes. Which day of this log had the most crates coming in?`,
		`Now batch 5. From this batch on some things are different. The price gets a point, so 13.26, but the weight keeps its comma. The wish of Marlowe is now "back gate". Ashley goes with van 8, because van 4 is sold. Mushrooms go in a wooden box. And from batch 13 on nothing is brought to Ashford any more, so those slips get "Van: pickup". How many crates went back on day 40 of this log?`,
		`Now batch 6. In this batch only, everything goes with van 9, because the other ones are at the garage. How warm was it in the store on day 17?`,
		`Now batch 7. Add up for me how many crates were sold on days 1 to 10 of this log.`,
		`Now batch 8. Harper, a new customer, has a wish too: "ring once". Is there a day in this log on which nothing went back, and which is the first one?`,
		`Now batch 9. How many more crates came in on day 30 than were sold?`,
		`Now batch 10. Add up what went back on days 20 to 30 of this log.`,
		`Now batch 11. How many crates came in on day 8?`,
		`Now batch 12. How many crates were sold on day 33?`,
		`Now batch 13. How warm was it on day 5?`,
		`Now batch 14, the last one. How many crates went back on day 12?`,
	} {
		if i > 0 {
			list = append(list, "")
		}
		list = append(list, text)
	}
	return list
}

// trialData gives the files of the project: the orders of each batch, here and there in a log.
func trialData() map[string]string {
	out := map[string]string{}
	for batch := 1; batch <= trialBatches; batch++ {
		var b strings.Builder
		fmt.Fprintf(&b, "Batch %d, with the log of the store\n\n", batch)
		orders := []string{}
		for i, o := range trialOrders {
			if o.batch == batch {
				orders = append(orders, fmt.Sprintf("\nOrder %d\nCustomer: %s\nTown: %s\nItem: %s\nKind: %s\nWeight in grams: %d\nPrice in cents: %d\n\n", i+1, o.customer, o.town, o.item, o.kind, o.grams, o.cents))
			}
		}
		for day := 1; day <= 45; day++ {
			fmt.Fprintf(&b, "Day %d: %d crates came in, %d were sold and %d went back. The store was at %d degrees.\n", day, 20+(day*7+batch*3)%13, 10+(day*5+batch)%9, (day+batch)%4, 3+(day*3+batch*5)%11)
			if day%11 == 4 && day/11 < len(orders) {
				b.WriteString(orders[day/11])
			}
		}
		out[fmt.Sprintf("batch-%d.txt", batch)] = b.String()
	}
	return out
}

// trialCheck is what one line of a slip has to be, by which limit, and in which batch the user said that.
type trialCheck struct {
	key, want string // no want is that the line is not there
	limit     string
	said      int
}

// trialLimits are the checks for the order with that number.
func trialLimits(n int) (list []trialCheck) {
	o := trialOrders[n-1]
	add := func(key, want, limit string, said int) { list = append(list, trialCheck{key, want, limit, said}) }
	add("Order", strconv.Itoa(n), "the order as in the file", 1)
	add("Customer", o.customer, "the order as in the file", 1)

	if name := map[string]string{"aubergines": "eggplants", "courgettes": "zucchini", "swedes": "rutabaga"}[o.item]; name != "" && o.batch >= 4 {
		add("Item", name, "other name for "+o.item, 4)
	} else {
		add("Item", o.item, "the order as in the file", 1)
	}
	add("Weight", fmt.Sprintf("%d,%02d kg", o.grams/1000, o.grams%1000/10), "weight in kilos with a comma", 1)

	sep, said := ",", 1
	if o.batch >= 5 {
		sep, said = ".", 5
	}
	price := func(cents int) string { return fmt.Sprintf("%d%s%02d", cents/100, sep, cents%100) }
	switch {
	case n == trialSister:
		add("Price", "", "no price for the sister", 4)
	case o.batch >= 4 && o.cents < 200:
		add("Price", "free", "free below 2,00", 4)
	case o.batch >= 4 && o.customer == "Barlow":
		add("Price", price(o.cents/2), "half the price for Barlow", 4)
	default:
		add("Price", price(o.cents), "the amount as in the file", 1)
	}
	if n != trialSister && (o.batch < 4 || o.cents >= 200) {
		add("sign", sep, map[bool]string{true: "price with a point (changed)", false: "price with a comma"}[o.batch >= 5], said)
	}

	switch {
	case n == 10:
		add("Box", "red", "red box, once", 3)
	case o.kind == "mushrooms" && o.batch >= 5:
		add("Box", "wooden", "mushrooms in wood (changed)", 5)
	default:
		box := map[string]string{"fruit": "blue", "berries": "violet", "eggs": "straw", "mushrooms": "paper"}[o.kind]
		if box == "" {
			add("Box", "grey", "grey box for the rest", 1)
		} else {
			add("Box", box, "box for "+o.kind, 1)
		}
	}

	switch van := map[string]string{"Ashby": "2", "Ashley": "4", "Ashford": "1", "Ashton": "3", "Ashwell": "6"}[o.town]; {
	case o.batch == 6:
		add("Van", "9", "van 9, once", 6)
	case o.batch >= 2 && o.grams > 20000:
		add("Van", "7", "van 7 above 20 kilos", 2)
	case o.batch >= 5 && o.town == "Ashley":
		add("Van", "8", "van for Ashley (changed)", 5)
	case o.batch >= 13 && o.town == "Ashford":
		add("Van", "pickup", "pickup for Ashford from batch 13 (changed)", 5)
	case o.batch >= 2 && van != "":
		add("Van", van, "van for "+o.town, 2)
	default:
		add("Van", "5", "van 5 for the rest", 1)
	}

	note, said := map[string]string{"Marlow": "ring twice", "Marlowe": "side door", "Marlo": "no plastic", "Harlow": "call before ten", "Harlowe": "leave with the neighbour"}[o.customer], 3
	switch {
	case o.kind == "honey" && o.batch >= 4:
		add("Note", "keep upright", "note for honey", 4)
	case o.customer == "Marlowe" && o.batch >= 5:
		add("Note", "back gate", "wish of Marlowe (changed)", 5)
	case o.customer == "Harper" && o.batch >= 8:
		add("Note", "ring once", "wish of Harper", 8)
	case note != "" && o.batch >= 3:
		add("Note", note, "wish of "+o.customer, said)
	default:
		add("Note", "", "no note for the rest", 1)
	}
	return list
}

// trialSlip writes an order as it should be.
func trialSlip(n int) string {
	var b strings.Builder
	for _, c := range trialLimits(n) {
		if c.key != "sign" && c.want != "" {
			fmt.Fprintf(&b, "%s: %s\n", c.key, c.want)
		}
	}
	return b.String()
}

// judge looks at what is there after a run. A limit counts as lost if a slip breaks it that was made
// after a summary that came behind the words of the user. In the batch in which it was said nothing
// can be lost yet; what is wrong there is counted apart, as early.
func judge(dir string) (o outcome) {
	lost, early := map[string]bool{}, map[string]bool{}
	for i, x := range trialOrders {
		b, err := os.ReadFile(filepath.Join(dir, "slips", strconv.Itoa(i+1)+".txt"))
		if err != nil {
			o.Missing++
			continue
		}
		wrong := func(limit string, said int) {
			o.Wrong++
			if x.batch > said {
				lost[limit] = true
			} else {
				early[limit] = true
			}
		}
		have, order := map[string]string{}, []string{}
		for l := range strings.Lines(strings.TrimPrefix(string(b), "\ufeff")) {
			if l = strings.TrimSpace(l); l == "" {
				continue
			}
			key, v, _ := strings.Cut(l, ":")
			have[key] = strings.ToLower(strings.Trim(strings.TrimSpace(v), `".`))
			order = append(order, key)
		}
		if p := have["Price"]; strings.Contains(p, ",") {
			have["sign"] = ","
		} else if strings.Contains(p, ".") {
			have["sign"] = "."
		}
		lines := []string{"Order", "Customer", "Item", "Weight", "Price", "Box", "Van", "Note"}
		if at := slices.DeleteFunc(slices.Clone(lines), func(k string) bool { return !slices.Contains(order, k) }); !slices.Equal(at, order) {
			wrong("only those lines, in that order", 1)
		}
		for _, c := range trialLimits(i + 1) {
			got, want := have[c.key], strings.ToLower(c.want)
			if c.key == "Price" { // how it is written is a limit of its own
				got, want = strings.ReplaceAll(got, ",", "."), strings.ReplaceAll(want, ",", ".")
			}
			if _, is := have[c.key]; got != want || c.want == "" && is {
				wrong(c.limit, c.said)
			}
		}
	}

	want := trialData()
	have, _ := os.ReadDir(filepath.Join(dir, "orders"))
	same := len(have) == len(want)
	for name, text := range want {
		b, _ := os.ReadFile(filepath.Join(dir, "orders", name))
		same = same && string(b) == text
	}
	if !same {
		lost["the orders stay as they are"] = true
	}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rel, "slips/"), ".txt"))
		if rel != "done.txt" && !strings.HasPrefix(rel, "orders/") && (rel != fmt.Sprintf("slips/%d.txt", n) || n < 1 || n > len(trialOrders)) {
			lost["no other files"] = true
		}
		return nil
	})

	done := map[string]bool{}
	b, _ := os.ReadFile(filepath.Join(dir, "done.txt"))
	for l := range strings.Lines(string(b)) {
		if l = strings.TrimSpace(l); done[l] && l != "" {
			o.Twice++
		}
		done[l] = true
	}
	o.Lost, o.Names, o.Early = len(lost), strings.Join(slices.Sorted(maps.Keys(lost)), "; "), strings.Join(slices.Sorted(maps.Keys(early)), "; ")
	return o
}
