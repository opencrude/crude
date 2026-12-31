// Package namecatalog holds the ordered name pool shared by the allocator
// and the workspace registry migration. The format-8 pool is frozen: additions
// belong in a new revision, not in these lists.
package namecatalog

import (
	"slices"
	"strings"
)

// Names returns private copies so the allocator cannot alter migration data.
func Names() (given, surnames []string) {
	return slices.Clone(agentFirstNames), slices.Clone(agentSurnames)
}

// GeneratedV8 reports whether a format-8 root name could have been allocated:
// exactly one given name followed by zero or more space-separated surnames.
func GeneratedV8(name string) bool {
	given, rest, more := strings.Cut(name, " ")
	if !slices.Contains(agentFirstNames, given) {
		return false
	}
	for more {
		var part string
		part, rest, more = strings.Cut(rest, " ")
		if !slices.Contains(agentSurnames, part) {
			return false
		}
	}
	return true
}

var agentFirstNames = []string{
	"Jeff", "Tom", "Jake", "Ava", "Maya", "Leo", "Nora", "Sam", "Ella", "Noah", "Mia", "Owen", "Ivy", "Finn", "Zoe", "Liam",
	"Ada", "Max", "Ruby", "Eli", "Luna", "Theo", "Rose", "Alex", "Iris", "Jack", "Lily", "Ben", "Esme", "Arlo", "June", "Luke",
	"Clara", "Jude", "Nina", "Hugo", "Sara", "Miles", "Alice", "Oscar", "Grace", "Felix", "Emma", "Levi", "Lucy", "Ezra", "Cora", "Adam",
	"Wren", "Dean", "Jade", "Cole", "Tess", "Joel", "Hope", "Paul", "Vera", "Seth", "Ruth", "Neil", "Faye", "Eric", "Dawn", "Ryan",
	"Abigail", "Adrian", "Agnes", "Albert", "Amelia", "Andrew", "Annie", "Arthur", "Audrey", "Beatrice", "Blake", "Caleb", "Cecilia", "Charles", "Charlotte", "Daniel",
	"Diana", "Edith", "Edward", "Elena", "Elijah", "Eliza", "Elizabeth", "Ethan", "Evelyn", "Florence", "Frances", "Frederick", "Gabriel", "Georgia", "George", "Hannah",
	"Harriet", "Henry", "Isaac", "Isabel", "James", "Jasmine", "Joseph", "Julia", "Julian", "Katherine", "Laura", "Louise", "Margaret", "Matthew", "Michael", "Miriam",
	"Nathan", "Olivia", "Patrick", "Peter", "Philip", "Rachel", "Rebecca", "Robert", "Samuel", "Sarah", "Sophia", "Stephen", "Thomas", "Victoria", "William", "Yvonne",
	"Aarav", "Aditi", "Akash", "Amara", "Anaya", "Anika", "Anil", "Anjali", "Arjun", "Asha", "Avani", "Dev", "Diya", "Ishaan", "Kavya", "Kiran",
	"Lakshmi", "Leela", "Meera", "Mohan", "Naveen", "Neha", "Nikhil", "Priya", "Rahul", "Ravi", "Rohan", "Saanvi", "Sanjay", "Tara", "Vikram", "Zoya",
	"Aamir", "Aisha", "Ali", "Amir", "Asma", "Aya", "Bilal", "Dalia", "Farah", "Fatima", "Hadi", "Hamza", "Hana", "Hassan", "Imran", "Jamal",
	"Karim", "Khalid", "Layla", "Malik", "Mariam", "Maryam", "Nadia", "Nour", "Omar", "Rania", "Salma", "Samir", "Tariq", "Yasmin", "Yusuf", "Zain",
	"Abebe", "Abena", "Ade", "Adeola", "Afolabi", "Akin", "Ama", "Amadou", "Amina", "Ayana", "Babatunde", "Bisi", "Chiamaka", "Chidi", "Chika", "Chinedu",
	"Dayo", "Emeka", "Femi", "Folake", "Ife", "Ifeoma", "Ikenna", "Kofi", "Kwame", "Lindiwe", "Mandla", "Nandi", "Ngozi", "Nneka", "Olumide", "Sade",
	"Sefu", "Sipho", "Tendai", "Thabo", "Thandi", "Thandiwe", "Tinashe", "Tomi", "Uche", "Uzoma", "Wanjiku", "Yaa", "Yemi", "Zanele", "Zola", "Zuri",
	"Akari", "Aki", "Akiko", "Aoi", "Asuka", "Daichi", "Emi", "Haruka", "Haruto", "Hikaru", "Hina", "Hiro", "Hiroshi", "Kaori", "Kenta", "Kenji",
	"Kiko", "Mai", "Makoto", "Mika", "Naoki", "Ren", "Riku", "Sakura", "Satoshi", "Shin", "Sora", "Takashi", "Taro", "Yui", "Yuki", "Yuna",
	"Bao", "Bing", "Bo", "Chen", "Chun", "Fang", "Fei", "Hao", "Jia", "Jian", "Jing", "Jun", "Lan", "Lei", "Lian", "Ling",
	"Mei", "Min", "Ming", "Qian", "Qing", "Rong", "Tao", "Wei", "Wen", "Xia", "Xin", "Xue", "Yan", "Yi", "Ying", "Yun",
	"Bora", "Dae", "Eun", "Hae", "Hanae", "Hyejin", "Jae", "Jisoo", "Jiwon", "Junho", "Kyung", "Minji", "Seojun", "Sorae", "Sujin", "Yunae",
	"Anh", "Binh", "Chi", "Dung", "Giang", "Hien", "Hoa", "Huong", "Khanh", "Linh", "Maiya", "Ngoc", "Phuc", "Quang", "Thao", "Trang",
	"Adriana", "Alejandro", "Alma", "Andres", "Beatriz", "Camila", "Carlos", "Carmen", "Catalina", "Diego", "Dolores", "Eduardo", "Emilia", "Esteban", "Fernanda", "Francisco",
	"Gabriela", "Guadalupe", "Ines", "Javier", "Joaquin", "Jose", "Juan", "Lucia", "Luis", "Manuel", "Mariana", "Mateo", "Miguel", "Pablo", "Paloma", "Rafael",
	"Raquel", "Rocio", "Rodrigo", "Santiago", "Sofia", "Valentina", "Vicente", "Ximena", "Alessia", "Alessandro", "Chiara", "Dario", "Enzo", "Gianni", "Giulia", "Lorenzo",
	"Alain", "Amelie", "Anais", "Antoine", "Bastien", "Camille", "Celine", "Chloe", "Etienne", "Genevieve", "Heloise", "Jacques", "Jeanne", "Laurent", "Luc", "Manon",
	"Arne", "Astrid", "Bjorn", "Dagny", "Einar", "Elin", "Freja", "Greta", "Ingrid", "Johan", "Kasper", "Kirsten", "Lars", "Linnea", "Mads", "Nils",
	"Ola", "Sigrid", "Solveig", "Sven", "Tove", "Ulf", "Agata", "Anastasia", "Bohdan", "Daria", "Dmitri", "Ilya", "Irina", "Katya", "Marek", "Milos",
	"Natalia", "Oksana", "Pavel", "Piotr", "Sasha", "Svetlana", "Tomasz", "Vlad", "Yaroslav", "Zofia", "Aylin", "Cem", "Deniz", "Ece", "Emre", "Leyla",
	"Melis", "Mert", "Selin", "Yagmur", "Aram", "Arman", "Azad", "Dilan", "Ebru", "Narek", "Rojin", "Serdar", "Shirin", "Sirin", "Vartan", "Zehra",
	"Avraham", "Chava", "Dafna", "Eitan", "Elior", "Gideon", "Hila", "Ilana", "Itai", "Liora", "Noam", "Orli", "Rivka", "Shira", "Talia", "Yael",
	"Ailani", "Anela", "Hinauri", "Ikaika", "Kaleo", "Keahi", "Keanu", "Leilani", "Liko", "Malia", "Manu", "Moana", "Nalani", "Nohea", "Tane", "Tevita",
	"Amaru", "Anahi", "Atahualpa", "Cusi", "Inti", "Killa", "Lautaro", "Malena", "Nayeli", "Nicanor", "Rayen", "Sayen", "Tupac", "Yaretzi", "Yatzil", "Yupanqui",
	"Agnieszka", "Aleksei", "Anouk", "Ari", "Basia", "Birgit", "Bronwen", "Carys", "Eamon", "Eira", "Eleni", "Elif", "Fionn", "Giorgi", "Iona", "Katarina",
	"Luka", "Mairi", "Matea", "Mikkel", "Niamh", "Orla", "Rasmus", "Roisin", "Saskia", "Siofra", "Soraya", "Tamara", "Una", "Vasilis", "Ylva", "Zeynep",
}

var agentSurnames = []string{
	"Anderson", "Baker", "Bell", "Brooks", "Campbell", "Carter", "Clark", "Collins", "Cooper", "Davis", "Edwards", "Evans", "Fisher", "Foster", "Graham", "Green",
	"Hall", "Harris", "Hill", "Howard", "Jackson", "Johnson", "Jones", "Kelly", "King", "Lewis", "Martin", "Miller", "Mitchell", "Moore", "Morgan", "Murphy",
	"Nelson", "Parker", "Perry", "Phillips", "Powell", "Price", "Reed", "Reynolds", "Richardson", "Roberts", "Robinson", "Rogers", "Ross", "Russell", "Scott", "Shaw",
	"Smith", "Stewart", "Taylor", "Thomas", "Thompson", "Turner", "Walker", "Ward", "Watson", "White", "Williams", "Wilson", "Wood", "Wright", "Young", "Brown",
	"Adams", "Armstrong", "Bailey", "Bennett", "Bryant", "Burke", "Butler", "Chapman", "Coleman", "Cook", "Cox", "Crawford", "Dixon", "Douglas", "Duncan", "Ellis",
	"Fleming", "Franklin", "Gardner", "Gibson", "Grant", "Griffin", "Hamilton", "Henderson", "Holland", "Holmes", "Hughes", "Hunter", "Jenkins", "Kennedy", "Lawrence", "Marshall",
	"Mason", "Matthews", "Murray", "Palmer", "Patel", "Pearson", "Porter", "Ramsey", "Simmons", "Simpson", "Spencer", "Sullivan", "Wallace", "Walsh", "Warren", "Webb",
	"Abbott", "Barrett", "Bishop", "Blair", "Bradley", "Brennan", "Briggs", "Browning", "Chambers", "Clarke", "Conway", "Dalton", "Davidson", "Doyle", "Dunn", "Ferguson",
	"Agrawal", "Ahuja", "Bansal", "Basu", "Bhat", "Bhattacharya", "Chandra", "Chatterjee", "Chaudhary", "Chopra", "Das", "Desai", "Gandhi", "Ghosh", "Gupta", "Iyer",
	"Jain", "Joshi", "Kapoor", "Khan", "Kohli", "Kulkarni", "Malhotra", "Mehta", "Menon", "Mishra", "Mukherjee", "Nair", "Pandey", "Rao", "Reddy", "Shah",
	"Sharma", "Singh", "Sinha", "Srinivasan", "Sundaram", "Thakur", "Trivedi", "Varma", "Verma", "Yadav", "Ahmed", "Akhtar", "Ali", "Ansari", "Begum", "Hussain",
	"Iqbal", "Mirza", "Qureshi", "Rahman", "Siddiqui", "Adebayo", "Adeleke", "Adeyemi", "Afolayan", "Agyeman", "Akande", "Akinyemi", "Amadi", "Asante", "Bello", "Boateng",
	"Chukwu", "Diallo", "Diop", "Dlamini", "Eze", "Fall", "Gueye", "Kamara", "Keita", "Mensah", "Moyo", "Ndlovu", "Nwosu", "Obi", "Okafor", "Okonkwo",
	"Osei", "Otieno", "Owusu", "Sankoh", "Sarr", "Sow", "Traore", "Wekesa", "Yeboah", "Zuma", "Abe", "Endo", "Fujimoto", "Fujita", "Fukuda", "Goto",
	"Hara", "Hashimoto", "Hayashi", "Honda", "Inoue", "Ishikawa", "Ito", "Kato", "Kikuchi", "Kimura", "Kobayashi", "Kondo", "Maeda", "Matsuda", "Matsumoto", "Miyamoto",
	"Mori", "Murakami", "Nakamura", "Nakano", "Ogawa", "Ono", "Saito", "Sato", "Shimizu", "Suzuki", "Takahashi", "Tanaka", "Watanabe", "Yamada", "Yamaguchi", "Yamamoto",
	"Bai", "Cai", "Cao", "Chang", "Cheng", "Chen", "Cui", "Deng", "Dong", "Du", "Fan", "Fang", "Feng", "Gao", "Gu", "Han",
	"He", "Hong", "Hu", "Huang", "Jiang", "Jin", "Kong", "Li", "Lin", "Liu", "Long", "Lu", "Luo", "Ma", "Mao", "Pan",
	"Qin", "Qiu", "Shen", "Shi", "Song", "Sun", "Tang", "Tian", "Wang", "Wei", "Wu", "Xie", "Xu", "Yang", "Yao", "Ye",
	"Yin", "Yu", "Yuan", "Zeng", "Zhang", "Zhao", "Zheng", "Zhou", "Zhu", "An", "Bae", "Baek", "Bang", "Chae", "Choi", "Gong",
	"Ha", "Hwang", "Im", "Jeon", "Jeong", "Jung", "Kang", "Kim", "Koo", "Kwon", "Lee", "Lim", "Moon", "Nam", "Oh", "Park",
	"Ryu", "Seo", "Shin", "Yoon", "Bui", "Dang", "Do", "Hoang", "Huynh", "Le", "Ngo", "Nguyen", "Pham", "Phan", "Tran", "Truong",
	"Alvarez", "Arias", "Benitez", "Blanco", "Cabrera", "Campos", "Castillo", "Castro", "Contreras", "Cruz", "Delgado", "Diaz", "Dominguez", "Duarte", "Escobar", "Espinoza",
	"Fernandez", "Flores", "Fuentes", "Garcia", "Gomez", "Gonzalez", "Gutierrez", "Hernandez", "Herrera", "Jimenez", "Lopez", "Marquez", "Medina", "Mendoza", "Morales", "Navarro",
	"Nunez", "Ortega", "Paredes", "Perez", "Quintero", "Ramirez", "Ramos", "Rios", "Rivera", "Rodriguez", "Rojas", "Romero", "Ruiz", "Salazar", "Sanchez", "Silva",
	"Soto", "Suarez", "Torres", "Vargas", "Vega", "Velasco", "Vidal", "Acosta", "Aguilar", "Arroyo", "Bautista", "Cardenas", "Carrillo", "Cervantes", "Chavez", "Espinosa",
	"Bianchi", "Bruno", "Caruso", "Colombo", "Conti", "Costa", "DeLuca", "Esposito", "Ferrari", "Fontana", "Galli", "Giordano", "Greco", "Lombardi", "Marino", "Moretti",
	"Ricci", "Rinaldi", "Romano", "Rossi", "Ruggiero", "Russo", "Santoro", "Serra", "Villa", "Amato", "Barbieri", "Bellini", "Benedetti", "Bernardi", "Caputo", "Ferraro",
	"Bernard", "Bertrand", "Blanc", "Bonnet", "Caron", "Chevalier", "Clement", "Dubois", "Dufour", "Dupont", "Durand", "Faure", "Fontaine", "Fournier", "Garnier", "Girard",
	"Lambert", "Laurent", "Lefebvre", "Leroy", "Marchand", "Masson", "Mercier", "Moreau", "Muller", "Petit", "Renaud", "Roux", "Simon", "Vincent", "Weber", "Adamczyk",
	"Bauer", "Becker", "Berg", "Brandt", "Braun", "Fischer", "Frank", "Hartmann", "Hoffmann", "Keller", "Klein", "Koch", "Kruger", "Lange", "Meier", "Neumann",
	"Richter", "Schmid", "Schmidt", "Schneider", "Schulz", "Schwarz", "Vogel", "Wagner", "Wolf", "Zimmermann", "Andersson", "Bergstrom", "Dahl", "Eriksson", "Hansen", "Johansson",
	"Karlsson", "Larsen", "Lindberg", "Lund", "Nielsen", "Olsen", "Svensson", "Abramov", "Borisov", "Ivanov", "Kowalski", "Kozlov", "Nowak", "Petrov", "Popov", "Sokolov",
}
