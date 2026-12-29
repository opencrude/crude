package session

import "strings"

// How a listener expects a name of the catalog to sound. A name that several
// people of any gender have, such as Sam or Yuki, is in neither list, and any
// voice fits it. The same is true for a name that a person gave.
var (
	femaleNames = nameSet(`
		Ava Maya Nora Ella Mia Ivy Zoe Ada Ruby Luna Rose Iris Lily Esme June Clara Nina Sara Alice Grace Emma Lucy Cora Jade Tess Hope Vera Ruth Faye Dawn
		Abigail Agnes Amelia Annie Audrey Beatrice Cecilia Charlotte Diana Edith Elena Eliza Elizabeth Evelyn Florence Frances Georgia Hannah Harriet Isabel Jasmine Julia Katherine Laura Louise Margaret Miriam Olivia Rachel Rebecca Sarah Sophia Victoria Yvonne
		Aditi Amara Anaya Anika Anjali Asha Avani Diya Kavya Lakshmi Leela Meera Neha Priya Saanvi Tara Zoya
		Aisha Asma Aya Dalia Farah Fatima Hana Layla Mariam Maryam Nadia Rania Salma Yasmin
		Abena Ama Amina Ayana Chiamaka Folake Ifeoma Lindiwe Nandi Nneka Sade Thandi Thandiwe Wanjiku Yaa Zanele Zuri
		Akari Akiko Asuka Emi Haruka Hina Kaori Kiko Mai Mika Sakura Yui Yuna
		Lan Ling Mei Xia Xue Ying Bora Hanae Hyejin Minji Sujin Yunae Hoa Huong Linh Maiya Thao Trang
		Adriana Alma Beatriz Camila Carmen Catalina Dolores Emilia Fernanda Gabriela Ines Lucia Mariana Paloma Raquel Rocio Sofia Valentina Ximena Alessia Chiara Giulia
		Amelie Anais Celine Chloe Genevieve Heloise Jeanne Manon Astrid Dagny Elin Freja Greta Ingrid Kirsten Linnea Sigrid Solveig Tove
		Agata Anastasia Daria Irina Katya Natalia Oksana Svetlana Zofia Aylin Ece Leyla Melis Selin Ebru Rojin Shirin Sirin Zehra
		Chava Dafna Hila Ilana Liora Orli Rivka Shira Talia Yael Anela Hinauri Leilani Malia Moana Nalani Anahi Killa Malena Nayeli Rayen Sayen Yaretzi Yatzil
		Agnieszka Anouk Basia Birgit Bronwen Carys Eira Eleni Elif Iona Katarina Mairi Matea Niamh Orla Roisin Saskia Siofra Soraya Tamara Una Ylva Zeynep`)
	maleNames = nameSet(`
		Jeff Tom Jake Leo Noah Owen Finn Liam Max Eli Theo Jack Ben Arlo Luke Jude Hugo Miles Oscar Felix Levi Ezra Adam Dean Cole Joel Paul Seth Neil Eric Ryan
		Adrian Albert Andrew Arthur Caleb Charles Daniel Edward Elijah Ethan Frederick Gabriel George Henry Isaac James Joseph Julian Matthew Michael Nathan Patrick Peter Philip Robert Samuel Stephen Thomas William
		Aarav Akash Anil Arjun Dev Ishaan Mohan Naveen Nikhil Rahul Ravi Rohan Sanjay Vikram
		Aamir Ali Amir Bilal Hadi Hamza Hassan Imran Jamal Karim Khalid Malik Omar Samir Tariq Yusuf Zain
		Abebe Afolabi Akin Amadou Babatunde Chidi Chinedu Emeka Ikenna Kofi Kwame Mandla Olumide Sefu Sipho Thabo
		Daichi Haruto Hiro Hiroshi Kenta Kenji Naoki Riku Satoshi Shin Takashi Taro
		Bo Hao Jian Tao Junho Seojun Phuc Quang
		Alejandro Andres Carlos Diego Eduardo Esteban Francisco Javier Joaquin Jose Juan Luis Manuel Mateo Miguel Pablo Rafael Rodrigo Santiago Vicente Alessandro Dario Enzo Gianni Lorenzo
		Alain Antoine Bastien Etienne Jacques Laurent Luc Arne Bjorn Einar Johan Kasper Lars Mads Nils Sven Ulf
		Bohdan Dmitri Ilya Marek Milos Pavel Piotr Tomasz Vlad Yaroslav Cem Emre Mert Aram Arman Azad Narek Serdar Vartan
		Avraham Eitan Gideon Itai Ikaika Kaleo Keanu Tane Tevita Amaru Atahualpa Lautaro Nicanor Tupac Yupanqui
		Aleksei Eamon Fionn Giorgi Luka Mikkel Rasmus Vasilis`)
)

func nameSet(names string) map[string]bool {
	set := make(map[string]bool)
	for name := range strings.FieldsSeq(names) {
		set[strings.ToLower(name)] = true
	}
	return set
}

// NameSounds is "female" or "male" for the voice that fits an agent's name, or
// empty when each voice does.
func NameSounds(name string) string {
	given, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(name)), " ")
	switch {
	case femaleNames[given]:
		return "female"
	case maleNames[given]:
		return "male"
	}
	return ""
}
